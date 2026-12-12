import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { IdentityProfile, Profile, Repository, RepositoryPolicy } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
import { serverFeatures } from '../lib/config'
import { clearErrors, errors } from '../state'
import { stubFetch } from '../test/fetch'
import { defaultPolicy, noKnowledge } from '../test/knowledge'
import RepositoriesView from './RepositoriesView.vue'

function repository(id: string, name: string, policy: Partial<RepositoryPolicy> = {}): Repository {
  return {
    id,
    name,
    default_branch: 'main',
    paused: false,
    created_at: '2026-12-01T00:00:00Z',
    profile_id: 'p1',
    profile_label: 'Personal',
    webhook: { state: 'off', reason_code: '', reason: '', token_kind: 'classic', verified_at: null, last_delivery_at: null },
    knowledge: noKnowledge,
    policy: { ...defaultPolicy, ...policy },
  }
}

const identity: IdentityProfile = {
  id: 'p1',
  label: 'Personal',
  git_name: 'Ada',
  git_email: 'p1@example.org',
  signing_key: '',
  fingerprint: '',
  default: true,
  confirmed: true,
  repositories: 0,
}
const profile: Profile = { git_name: 'Ada', git_email: 'p1@example.org', token: null, profiles: [identity] }

let wrapper: VueWrapper | null = null
let router: Router

/** A server that applies the policy patch and the pause flag of a repository. */
function server(initial: Repository[]) {
  const repositories = initial
  return stubFetch((request) => {
    if (request.method === 'GET' && request.url === '/api/v1/repositories') return { body: repositories }
    if (request.method === 'GET' && request.url === '/api/v1/profile') return { body: profile }
    const match = /^\/api\/v1\/repositories\/([^/]+)$/.exec(request.url)
    const found = repositories.find((r) => r.id === match?.[1])
    if (request.method === 'PATCH' && found) {
      const body = request.body as { policy?: Partial<RepositoryPolicy>; paused?: boolean }
      if (body.policy) found.policy = { ...found.policy, ...body.policy }
      if (body.paused !== undefined) found.paused = body.paused
      return { body: found }
    }
    return { status: 404, body: { error: 'not found' } }
  })
}

async function mountAt(url: string): Promise<VueWrapper> {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/', component: { template: '<div />' } },
      { path: '/:locale/:rest(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push(url)
  wrapper = mount(RepositoriesView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

const LIST = '/en-US/repositories'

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
  document.body.style.overflow = ''
})

describe('RepositoriesView settings dialog', () => {
  it('shows a compact row with badges and no inline settings', async () => {
    server([repository('r1', 'acme/app'), repository('r2', 'acme/foreign', { fork: 'me/foreign' })])
    const view = await mountAt(LIST)
    expect(view.findAll('[data-test="open-settings"]')).toHaveLength(2)
    expect(view.find('[data-test="advanced"]').exists()).toBe(false)
    expect(view.find('select[data-test="repository-profile"]').exists()).toBe(false)
    expect(view.findAll('[data-test="badge-fork"]').map((b) => b.text())).toEqual(['Fork me/foreign'])
    expect(view.find('[data-test="badge-careful"]').exists()).toBe(false)
  })

  it('marks a repository with the careful preset', async () => {
    server([
      repository('r1', 'acme/app', {
        write_agent_files: false,
        change_instruction_files: false,
        write_skills: false,
        write_decisions: false,
        write_concept: false,
        argus_merges: false,
        pull_request_mode: 'none',
      }),
    ])
    const view = await mountAt(LIST)
    expect(view.get('[data-test="badge-careful"]').text()).toBe('Careful')
  })

  it('opens the dialog with a button, sets the query and closes it with the close button', async () => {
    server([repository('r1', 'acme/app')])
    const view = await mountAt(LIST)
    expect(view.get('dialog').attributes('open')).toBeUndefined()

    await view.get('[data-test="open-settings"]').trigger('click')
    await flushPromises()
    const dialog = view.get('dialog[aria-label="Settings of acme/app"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(dialog.attributes('role')).toBe('dialog')
    expect(dialog.attributes('aria-modal')).toBe('true')
    expect(dialog.get('h2').text()).toBe('Settings of acme/app')
    expect(router.currentRoute.value.path).toBe(LIST)
    expect(router.currentRoute.value.query).toEqual({ settings: 'r1' })
    expect(document.body.style.overflow).toBe('hidden')

    await dialog.get('button[aria-label="Close"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
    expect(dialog.attributes('open')).toBeUndefined()
    expect(document.body.style.overflow).toBe('')
  })

  it('closes on Escape', async () => {
    server([repository('r1', 'acme/app')])
    const view = await mountAt(LIST)
    await view.get('[data-test="open-settings"]').trigger('click')
    await flushPromises()
    await view.get('dialog[aria-label="Settings of acme/app"]').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('closes on a click on the backdrop but not on the content', async () => {
    server([repository('r1', 'acme/app')])
    const view = await mountAt(LIST)
    await view.get('[data-test="open-settings"]').trigger('click')
    await flushPromises()
    const dialog = view.get('dialog[aria-label="Settings of acme/app"]')
    await dialog.get('.modal-body').trigger('click')
    expect(router.currentRoute.value.query).toEqual({ settings: 'r1' })
    await dialog.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('opens again from a link with the query and keeps the locale', async () => {
    server([repository('r1', 'acme/app'), repository('r2', 'acme/site')])
    const view = await mountAt('/de-DE/repositories?settings=r2')
    // The locale of the texts follows the address in the app shell. The view keeps the path as it is.
    const dialog = view.get('dialog[aria-label="Settings of acme/site"]')
    expect(dialog.attributes('open')).toBeDefined()
    expect(router.currentRoute.value.path).toBe('/de-DE/repositories')
  })

  it('drops a query that names no repository of the list', async () => {
    server([repository('r1', 'acme/app')])
    const view = await mountAt(`${LIST}?settings=nope`)
    expect(router.currentRoute.value.query).toEqual({})
    expect(view.findAll('dialog[open]')).toHaveLength(0)
  })

  it('closes with the back button', async () => {
    server([repository('r1', 'acme/app')])
    const view = await mountAt(LIST)
    await view.get('[data-test="open-settings"]').trigger('click')
    await flushPromises()
    expect(view.find('dialog[aria-label="Settings of acme/app"][open]').exists()).toBe(true)
    router.back()
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
    expect(view.find('dialog[aria-label^="Settings of"][open]').exists()).toBe(false)
  })

  it('pauses and resumes a repository inside the dialog', async () => {
    const { requests } = server([repository('r1', 'acme/app')])
    const view = await mountAt(`${LIST}?settings=r1`)
    expect(view.get('[data-test="state-badge"]').text()).toBe('Active')
    await view.get('[data-test="pause-switch"]').setValue(true)
    await flushPromises()
    expect(requests.filter((r) => r.method === 'PATCH')[0]?.body).toEqual({ paused: true })
    expect(view.get('[data-test="state-badge"]').text()).toBe('Paused')
    expect(errors).toHaveLength(0)
  })

  it('saves an advanced setting and the preset, and updates the badges of the row', async () => {
    const { requests } = server([repository('r1', 'acme/app')])
    const view = await mountAt(`${LIST}?settings=r1`)
    await view.get('[data-tab="advanced"]').trigger('click')
    await flushPromises()
    await view.get('[data-test="write-skills"]').setValue(false)
    await flushPromises()
    expect(requests.filter((r) => r.method === 'PATCH')[0]?.body).toEqual({ policy: { write_skills: false } })
    expect(view.find('[data-test="badge-careful"]').exists()).toBe(false)

    await view.get('[data-test="preset-foreign"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'PATCH')).toHaveLength(2)
    expect(view.get('[data-test="badge-careful"]').text()).toBe('Careful')

    await view.get('[data-test="fork"]').setValue('me/app')
    await view.get('[data-test="fork-save"]').trigger('click')
    await flushPromises()
    expect(view.get('[data-test="badge-fork"]').text()).toBe('Fork me/app')
  })

  it('asks before it closes with an unsaved fork', async () => {
    server([repository('r1', 'acme/app')])
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const view = await mountAt(`${LIST}?settings=r1`)
    await view.get('[data-tab="advanced"]').trigger('click')
    await view.get('[data-test="fork"]').setValue('me/app')
    await view.get('dialog[aria-label="Settings of acme/app"] button[aria-label="Close"]').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(router.currentRoute.value.query).toEqual({ settings: 'r1' })

    confirm.mockResolvedValue(true)
    await view.get('dialog[aria-label="Settings of acme/app"] button[aria-label="Close"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })
})
