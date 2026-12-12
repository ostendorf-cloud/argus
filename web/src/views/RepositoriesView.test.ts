import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { IdentityProfile, Profile, Repository, Webhook } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { serverFeatures } from '../lib/config'
import { clearErrors, errors } from '../state'
import { stubFetch, type Reply } from '../test/fetch'
import { defaultPolicy, noKnowledge, readKnowledge } from '../test/knowledge'
import RepositoriesView from './RepositoriesView.vue'

function repository(id: string, name: string, webhook: Partial<Webhook> = {}, profileId = 'p1'): Repository {
  return {
    id,
    name,
    default_branch: 'main',
    paused: false,
    created_at: '2026-12-01T00:00:00Z',
    profile_id: profileId,
    profile_label: profileId === 'p1' ? 'Personal' : 'Work',
    webhook: {
      state: 'off',
      reason_code: '',
      reason: '',
      token_kind: 'classic',
      verified_at: null,
      last_delivery_at: null,
      ...webhook,
    },
    knowledge: noKnowledge,
    policy: defaultPolicy,
  }
}

function identity(id: string, label: string, isDefault: boolean): IdentityProfile {
  return {
    id,
    label,
    git_name: 'Ada',
    git_email: `${id}@example.org`,
    signing_key: '',
    fingerprint: '',
    default: isDefault,
    confirmed: true,
    repositories: 0,
  }
}

// The Work profile comes first in the list on purpose: the default is not the first entry.
const profile: Profile = {
  git_name: 'Ada',
  git_email: 'p1@example.org',
  token: null,
  profiles: [identity('p2', 'Work', false), identity('p1', 'Personal', true)],
}

let wrapper: VueWrapper | null = null
let router: Router

function makeRouter(): Router {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/:locale/:rest(.*)*', component: { template: '<div />' } },
    ],
  })
  return router
}

function mountView(): VueWrapper {
  wrapper = mount(RepositoriesView, { attachTo: document.body, global: { plugins: [makeRouter()] } })
  return wrapper
}

/** Clicks Settings of the repository at the index. */
async function openSettings(view: VueWrapper, index = 0): Promise<void> {
  await view.findAll('[data-test="open-settings"]')[index]?.trigger('click')
  await flushPromises()
}

/** A fake server with a list of repositories. The delete answer can be overridden. */
function server(onDelete: () => Reply | undefined = () => undefined) {
  let repositories = [repository('r1', 'acme/app'), repository('r2', 'acme/site')]
  return stubFetch((request) => {
    if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
    if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
    const match = /^\/api\/v1\/repositories\/([^/]+)$/.exec(request.url)
    if (request.method === 'DELETE' && match) {
      const override = onDelete()
      if (override) return override
      repositories = repositories.filter((r) => r.id !== match[1])
      return { status: 204 }
    }
    return { status: 404, body: { error: 'not found' } }
  })
}

beforeEach(() => {
  clearErrors()
  setLocale('en')
  serverFeatures.webhooks = false
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('RepositoriesView add', () => {
  function addServer(list: Reply) {
    return stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: [] }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      if (request.url.startsWith('/api/v1/github/repositories')) return list
      if (request.method === 'POST' && request.url === '/api/v1/repositories') {
        return { body: repository('r9', (request.body as { name: string }).name) }
      }
      return { status: 404, body: { error: 'not found' } }
    })
  }

  it('fills the name and the default branch from a picked repository', async () => {
    const { requests } = addServer({
      body: {
        repositories: [
          { name: 'acme/app', default_branch: 'trunk', private: false, archived: false, added: false },
        ],
        truncated: false,
      },
    })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await view.get('[data-test="repo-option"]').trigger('click')
    expect((view.get('#repo-name').element as HTMLInputElement).value).toBe('acme/app')
    expect((view.get('#repo-branch').element as HTMLInputElement).value).toBe('trunk')

    await view.get('form').trigger('submit')
    await flushPromises()
    const posts = requests.filter((r) => r.method === 'POST')
    expect(posts).toHaveLength(1)
    // The default profile is preselected, although it is the second entry of the list.
    expect(posts[0]?.body).toEqual({ name: 'acme/app', default_branch: 'trunk', profile_id: 'p1' })
  })

  it('offers the profiles with the default preselected and sends the chosen one', async () => {
    const { requests } = addServer({ body: { repositories: [], truncated: false } })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    const select = view.get('[data-test="new-repository-profile"]')
    expect(select.findAll('option').map((option) => option.text())).toEqual(['Work', 'Personal (default)'])
    expect((select.element as HTMLSelectElement).value).toBe('p1')
    await select.setValue('p2')
    await view.get('#repo-name').setValue('acme/typed')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({ name: 'acme/typed', default_branch: '', profile_id: 'p2' })
  })

  it('changes the profile of a repository from its row', async () => {
    const { requests } = stubFetch((request) => {
      if (request.url === '/api/v1/repositories') return { body: [repository('r1', 'acme/app')] }
      if (request.url === '/api/v1/profile') return { body: profile }
      if (request.method === 'PATCH' && request.url === '/api/v1/repositories/r1') {
        return { body: repository('r1', 'acme/app', {}, 'p2') }
      }
      return { status: 404, body: { error: 'not found' } }
    })
    const view = mountView()
    await flushPromises()
    expect(view.get('[data-test="repository-profile-label"]').text()).toBe('Personal')
    await openSettings(view)
    const select = view.get('[data-test="repository-profile"]')
    expect((select.element as HTMLSelectElement).value).toBe('p1')
    await select.setValue('p2')
    await flushPromises()
    const patches = requests.filter((r) => r.method === 'PATCH')
    expect(patches).toHaveLength(1)
    expect(patches[0]?.body).toEqual({ profile_id: 'p2' })
    expect(view.get('[data-test="repository-profile-label"]').text()).toBe('Work')
    expect(errors).toHaveLength(0)
  })

  it('still adds a typed name when GitHub fails', async () => {
    const { requests } = addServer({ status: 502, body: { error: 'GitHub did not list the repositories: boom' } })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    expect(view.get('[data-test="picker-failure"]').text()).toContain('boom')
    await view.get('#repo-name').setValue('acme/typed')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({ name: 'acme/typed', default_branch: '', profile_id: 'p1' })
    expect(errors).toHaveLength(0)
  })
})

describe('RepositoriesView agent files', () => {
  function knowledgeServer(repositories: Repository[], onPrepare: () => Reply = () => ({ body: { id: 'w1' } })) {
    return stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      const match = /^\/api\/v1\/repositories\/([^/]+)\/(prepare|knowledge\/refresh)$/.exec(request.url)
      if (request.method === 'POST' && match?.[2] === 'prepare') return onPrepare()
      if (request.method === 'POST' && match?.[2] === 'knowledge/refresh') {
        return { body: { ...readKnowledge({ has_agents_md: true, has_claude_md: true, has_skills_link: true, skill_count: 3 }), skills: [] } }
      }
      return { status: 404, body: { error: 'not found' } }
    })
  }

  function withKnowledge(id: string, name: string, knowledge: Repository['knowledge']): Repository {
    return { ...repository(id, name), knowledge }
  }

  it('shows the marks, the count of skills and the problems of each repository', async () => {
    knowledgeServer([
      withKnowledge('r1', 'acme/app', readKnowledge({ has_agents_md: true, has_claude_md: true, has_skills_link: true, skill_count: 3, skill_problems: 1 })),
      withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true })),
      withKnowledge('r3', 'acme/new', noKnowledge),
    ])
    const view = mountView()
    await flushPromises()
    const cells = view.findAll('[data-test="knowledge-cell"]')
    expect(cells).toHaveLength(3)
    expect(cells[0]?.get('[data-test="mark-agents"]').text()).toBe('AGENTS.md')
    expect(cells[0]?.get('[data-test="mark-agents"]').classes()).toContain('good')
    expect(cells[0]?.get('[data-test="mark-link"]').text()).toBe('Link .claude/skills')
    expect(cells[0]?.get('[data-test="mark-skills"]').text()).toBe('3 skills')
    expect(cells[0]?.get('[data-test="mark-problems"]').text()).toBe('Problems: 1')
    expect(cells[1]?.get('[data-test="mark-claude"]').text()).toBe('No CLAUDE.md')
    expect(cells[1]?.get('[data-test="mark-claude"]').classes()).toContain('warn')
    expect(cells[1]?.get('[data-test="mark-link"]').text()).toBe('No link .claude/skills')
    expect(cells[1]?.find('[data-test="mark-problems"]').exists()).toBe(false)
    expect(cells[2]?.get('[data-test="knowledge-unread"]').text()).toBe('Not read yet')
  })

  it('hides Prepare and the concept link when the settings of the repository do not allow them', async () => {
    const off = (name: string, policy: Partial<Repository['policy']>, knowledge = readKnowledge({ has_agents_md: true })): Repository => ({
      ...withKnowledge('r' + name, 'acme/' + name, knowledge),
      policy: { ...defaultPolicy, ...policy },
    })
    knowledgeServer([
      off('plain', {}),
      off('files', { write_agent_files: false }),
      off('skills', { write_skills: false }),
      off('concept', { write_concept: false }),
      off('has-concept', { write_concept: false }, readKnowledge({ has_agents_md: true, has_concept: true })),
    ])
    const view = mountView()
    await flushPromises()
    const cells = view.findAll('[data-test="knowledge-cell"]')
    expect(cells.map((cell) => cell.find('[data-test="prepare"]').exists())).toEqual([true, false, false, true, true])
    expect(view.findAll('[data-test="concept-link"]').length).toBe(4)
  })

  it('hides Prepare when every file exists, while nothing is read and while an item adds the files', async () => {
    knowledgeServer([
      withKnowledge('r1', 'acme/app', readKnowledge({ has_agents_md: true, has_claude_md: true, has_skills_link: true })),
      withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true })),
      withKnowledge('r3', 'acme/new', noKnowledge),
      withKnowledge('r4', 'acme/busy', readKnowledge({ prepare_open: true })),
    ])
    const view = mountView()
    await flushPromises()
    const cells = view.findAll('[data-test="knowledge-cell"]')
    expect(cells.map((cell) => cell.find('[data-test="prepare"]').exists())).toEqual([false, true, false, false])
    expect(cells[3]?.get('[data-test="prepare-open"]').text()).toContain('A work item adds the files.')
    // Every repository can be read again.
    expect(view.findAll('[data-test="knowledge-refresh"]')).toHaveLength(4)
  })

  it('makes the work item on Prepare and reads the list again', async () => {
    let repositories = [withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true }))]
    const { requests } = stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      if (request.method === 'POST' && request.url === '/api/v1/repositories/r2/prepare') {
        repositories = [withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true, prepare_open: true }))]
        return { body: { id: 'w1' } }
      }
      return { status: 404, body: { error: 'not found' } }
    })
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="prepare"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST').map((r) => r.url)).toEqual(['/api/v1/repositories/r2/prepare'])
    expect(view.find('[data-test="prepare"]').exists()).toBe(false)
    expect(view.find('[data-test="prepare-open"]').exists()).toBe(true)
    expect(errors).toHaveLength(0)
  })

  it('shows the 409 of a second click and keeps the page', async () => {
    const text = 'a work item that adds the agent files is open already'
    knowledgeServer([withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true }))], () => ({
      status: 409,
      body: { error: text },
    }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="prepare"]').trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual([text])
    expect(view.find('[data-test="knowledge-cell"]').exists()).toBe(true)
  })

  it('reads the files again on Refresh and shows the new marks', async () => {
    const { requests } = knowledgeServer([withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true }))])
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="knowledge-refresh"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST').map((r) => r.url)).toEqual(['/api/v1/repositories/r2/knowledge/refresh'])
    expect(view.get('[data-test="mark-skills"]').text()).toBe('3 skills')
    expect(view.find('[data-test="prepare"]').exists()).toBe(false)
  })

  it('shows the text of the code of the last read next to the old marks', async () => {
    knowledgeServer([
      withKnowledge('r1', 'acme/app', readKnowledge({ has_agents_md: true, error: 'rate_limited' })),
      withKnowledge('r2', 'acme/site', readKnowledge({ error: 'truncated' })),
    ])
    const view = mountView()
    await flushPromises()
    const errors = view.findAll('[data-test="knowledge-error"]')
    expect(errors[0]?.text()).toBe('The last read failed: GitHub limits the requests of your token for now.')
    expect(errors[1]?.text()).toContain('too many files')
    expect(view.get('[data-test="mark-agents"]').classes()).toContain('good')
  })

  it('never shows a text that is no known code', async () => {
    knowledgeServer([withKnowledge('r1', 'acme/app', readKnowledge({ error: '<img src=x onerror=alert(1)>' }))])
    const view = mountView()
    await flushPromises()
    const error = view.get('[data-test="knowledge-error"]')
    expect(error.text()).toBe('The last read failed: GitHub did not answer, or the files could not be read.')
    expect(error.find('img').exists()).toBe(false)
  })

  it('hints that a link for AGENTS.md or CLAUDE.md gives sessions nothing', async () => {
    knowledgeServer([
      withKnowledge('r1', 'acme/app', readKnowledge({ has_agents_md: true, has_claude_md: true, instruction_link: true })),
      withKnowledge('r2', 'acme/site', readKnowledge({ has_agents_md: true })),
    ])
    const view = mountView()
    await flushPromises()
    const hints = view.findAll('[data-test="knowledge-cell"]').map((cell) => cell.find('[data-test="instruction-link-hint"]').exists())
    expect(hints).toEqual([true, false])
    expect(view.get('[data-test="instruction-link-hint"]').text()).toBe('AGENTS.md or CLAUDE.md is a link. Sessions get only regular files.')
    expect(view.get('[data-test="mark-claude"]').classes()).toContain('good')
  })
})

describe('RepositoriesView layouts', () => {
  // The wide table and the stacked cards are one markup: a container query in the style sheet
  // turns the rows into cards. The test DOM cannot run it, so the test checks both halves.
  it('holds every fact and every action in one row, so the table and the cards show the same', async () => {
    stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') {
        return { body: [{ ...repository('r1', 'acme/app'), knowledge: readKnowledge({ has_concept: true }) }] }
      }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      return { status: 404, body: { error: 'not found' } }
    })
    const view = mountView()
    await flushPromises()
    const row = view.get('tbody tr')
    // Each fact outside the name and the actions has the name of its column for the card.
    const cells = row.findAll('td')
    const named = cells.filter((cell) => cell.attributes('data-label'))
    expect(named.length).toBe(cells.length - 1)
    expect(named.every((cell) => (cell.attributes('data-label') ?? '').length > 0)).toBe(true)
    // The column that steps aside for the wide table is in the markup, so the card has the line.
    expect(row.find('td.extra[data-label="Concept"]').exists()).toBe(true)
    // The actions sit in the last cell of the same row.
    const actions = cells[cells.length - 1]!
    expect(actions.find('[data-test="open-settings"]').exists()).toBe(true)
    expect(actions.find('[data-test="concept-link"]').exists()).toBe(true)
    expect(actions.find('[data-test="remove-repository"]').exists()).toBe(true)
    expect(row.find('[data-test="knowledge-refresh"]').exists()).toBe(true)
  })
})

describe('RepositoriesView remove', () => {
  it('removes only after a confirm and refreshes the list', async () => {
    const { requests } = server()
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const view = mountView()
    await flushPromises()
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(2)

    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)

    confirm.mockResolvedValue(true)
    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    const deletes = requests.filter((r) => r.method === 'DELETE')
    expect(deletes).toHaveLength(1)
    expect(deletes[0]?.url).toBe('/api/v1/repositories/r1')
    expect(deletes[0]?.headers['X-Argus-CSRF']).toBe('1')
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(1)
    expect(view.text()).not.toContain('acme/app')
    expect(errors).toHaveLength(0)
  })

  it('shows the error of the server and keeps the repository on a 409', async () => {
    const text = 'the repository has work items that are not finished, finish or cancel them first'
    server(() => ({ status: 409, body: { error: text } }))
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const view = mountView()
    await flushPromises()

    await view.findAll('[data-test="remove-repository"]')[0]?.trigger('click')
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual([text])
    expect(view.findAll('[data-test="remove-repository"]')).toHaveLength(2)
  })
})

describe('RepositoriesView webhook', () => {
  /** A fake server. hookReply answers the create call. */
  function hookServer(repositories: Repository[], hookReply: (id: string) => Reply) {
    return stubFetch((request) => {
      if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
      if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
      if (request.url.startsWith('/api/v1/github/repositories')) return { body: { repositories: [], truncated: false } }
      const match = /^\/api\/v1\/repositories\/([^/]+)\/webhook(\?force=1)?$/.exec(request.url)
      if (match && request.method === 'POST') return hookReply(match[1] as string)
      if (match && request.method === 'DELETE') {
        return { body: repository(match[1] as string, 'acme/app') }
      }
      if (request.method === 'POST' && request.url === '/api/v1/repositories') {
        return { body: repository('r9', (request.body as { name: string }).name) }
      }
      return { status: 404, body: { error: 'not found' } }
    })
  }

  it('hides the option and the column while the server has no webhooks', async () => {
    hookServer([repository('r1', 'acme/app')], () => ({ status: 500 }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="webhook-cell"]').exists()).toBe(false)
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-test="webhook-checkbox"]').exists()).toBe(false)
  })

  it('asks for the webhook when the box is ticked', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([], () => ({ status: 500 }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await view.get('#repo-name').setValue('acme/hooked')
    await view.get('[data-test="webhook-checkbox"]').setValue(true)
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({
      name: 'acme/hooked',
      default_branch: '',
      profile_id: 'p1',
      webhook: true,
    })
  })

  it('does not ask for a webhook when the box stays empty', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([], () => ({ status: 500 }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="add-repository"]').trigger('click')
    await flushPromises()
    await view.get('#repo-name').setValue('acme/plain')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST')[0]?.body).toEqual({ name: 'acme/plain', default_branch: '', profile_id: 'p1' })
  })

  it('shows the state and the actions of each hook', async () => {
    serverFeatures.webhooks = true
    hookServer(
      [
        repository('r1', 'acme/off'),
        repository('r2', 'acme/ok', { state: 'verified' }),
        repository('r3', 'acme/silent', { state: 'no_deliveries' }),
      ],
      () => ({ status: 500 }),
    )
    const view = mountView()
    await flushPromises()
    const cells = view.findAll('[data-test="webhook-cell"]')
    expect(cells).toHaveLength(3)
    expect(cells[1]?.get('[data-test="webhook-state"]').text()).toBe('Verified')
    expect(cells[2]?.get('[data-test="webhook-state"]').text()).toBe('No deliveries')
    // The terms of the table explain themselves on hover: what Off, Active and Paused mean.
    expect(cells[0]?.get('span.muted').attributes('title')).toContain('No webhook')
    expect(view.get('[data-test="state-badge"]').attributes('title')).toBe('Argus works on this repository.')
    // The list only shows the state. The actions live in the dialog.
    expect(view.find('[data-test="webhook-create"]').exists()).toBe(false)

    await openSettings(view, 0)
    expect(view.find('[data-test="webhook-create"]').exists()).toBe(true)
    await router.push({ query: {} })
    await openSettings(view, 1)
    expect(view.get('[data-test="settings-webhook-state"]').text()).toBe('Verified')
    expect(view.find('[data-test="webhook-remove"]').exists()).toBe(true)
    expect(view.find('[data-test="webhook-recreate"]').exists()).toBe(false)
    await router.push({ query: {} })
    await openSettings(view, 2)
    expect(view.get('[data-test="settings-webhook-state"]').text()).toBe('No deliveries')
    expect(view.find('[data-test="webhook-recreate"]').exists()).toBe(true)
  })

  it('names the permission a token of each kind needs', async () => {
    serverFeatures.webhooks = true
    hookServer(
      [
        repository('r1', 'acme/classic', { state: 'failed', reason_code: 'permission', token_kind: 'classic' }),
        repository('r2', 'acme/fine', { state: 'failed', reason_code: 'permission', token_kind: 'fine_grained' }),
      ],
      () => ({ status: 500 }),
    )
    const view = mountView()
    await flushPromises()
    await openSettings(view, 0)
    const first = view.get('[data-test="webhook-help"]').text()
    await router.push({ query: {} })
    await openSettings(view, 1)
    const second = view.get('[data-test="webhook-help"]').text()
    expect(first).toContain('admin:repo_hook')
    expect(second).toContain('"Webhooks" with read and write')
    expect(first).toContain('Polling goes on')
  })

  it('creates a hook with a click and shows the answer', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([repository('r1', 'acme/app')], (id) => ({
      body: repository(id, 'acme/app', { state: 'pending' }),
    }))
    const view = mountView()
    await flushPromises()
    await openSettings(view)
    await view.get('[data-test="webhook-create"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/repositories/r1/webhook')
    expect(post?.headers['X-Argus-CSRF']).toBe('1')
    expect(view.get('[data-test="webhook-state"]').text()).toBe('Waiting for GitHub')
  })

  it('removes a hook with a click', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([repository('r1', 'acme/app', { state: 'verified' })], () => ({ status: 500 }))
    const view = mountView()
    await flushPromises()
    await openSettings(view)
    await view.get('[data-test="webhook-remove"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'DELETE' && r.url === '/api/v1/repositories/r1/webhook')).toBe(true)
    expect(view.find('[data-test="webhook-create"]').exists()).toBe(true)
  })

  it('sends the user through the second authorization when the scope is missing', async () => {
    serverFeatures.webhooks = true
    hookServer([repository('r1', 'acme/app')], (id) => ({
      body: repository(id, 'acme/app', { state: 'needs_scope', token_kind: 'oauth' }),
    }))
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign, search: '', pathname: '/en-US/repositories' })
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const view = mountView()
    await flushPromises()
    await openSettings(view)
    await view.get('[data-test="webhook-create"]').trigger('click')
    await flushPromises()
    expect(assign).toHaveBeenCalledTimes(1)
    const target = String(assign.mock.calls[0]?.[0])
    expect(target.startsWith('/auth/github/scope?scope=admin%3Arepo_hook&next=')).toBe(true)
    expect(decodeURIComponent(target)).toContain('/repositories?webhook=r1')
  })

  it('creates the hook after the way back from the second authorization', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([repository('r1', 'acme/app')], (id) => ({
      body: repository(id, 'acme/app', { state: 'pending' }),
    }))
    vi.stubGlobal('location', { ...window.location, assign: vi.fn(), search: '?webhook=r1', pathname: '/en-US/repositories' })
    mountView()
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST' && r.url === '/api/v1/repositories/r1/webhook')).toHaveLength(1)
  })

  it('says that the scope was denied and creates no hook', async () => {
    serverFeatures.webhooks = true
    const { requests } = hookServer([repository('r1', 'acme/app')], (id) => ({
      body: repository(id, 'acme/app', { state: 'pending' }),
    }))
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign, search: '?scope_denied=1&webhook=r1', pathname: '/en-US/repositories' })
    mountView()
    await flushPromises()
    expect(errors.map((notice) => notice.message)).toEqual([expect.stringContaining('did not allow Argus to manage webhooks')])
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
    expect(assign).not.toHaveBeenCalled()
  })
})
