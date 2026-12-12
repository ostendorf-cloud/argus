import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { KnowledgeItem, KnowledgeList, Repository } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import { defaultPolicy, noKnowledge } from '../test/knowledge'
import KnowledgeView from './KnowledgeView.vue'

function skill(name: string, fields: Partial<KnowledgeItem> = {}): KnowledgeItem {
  return {
    kind: 'skill',
    scope: 'repository',
    repository_id: 'r1',
    repository_name: 'acme/app',
    name,
    description: `About ${name}`,
    tags: [],
    paths: [],
    ci_job: '',
    source_url: `https://github.com/acme/app/blob/3f9c1d2a8b7e/.agents/skills/${name}/SKILL.md`,
    version: '3f9c1d2a8b7e4c5d6f708192a3b4c5d6e7f80912',
    problem: '',
    ...fields,
  }
}

const everything: KnowledgeItem[] = [
  skill('go-style', { tags: ['go'], paths: ['internal/**/*.go'], ci_job: 'lint' }),
  skill('broken', { problem: 'the file must start with a front matter block' }),
  skill('review', {
    scope: 'global',
    repository_id: '',
    repository_name: '',
    tags: ['review'],
    source_url: 'https://github.com/me/config/blob/9a8b7c6d5e4f/skills/review/SKILL.md',
    version: '9a8b7c6d5e4f30211203948576a6b5c4d3e2f101',
  }),
]

function repository(id: string, name: string): Repository {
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
    policy: defaultPolicy,
  }
}

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[]

/** The fake server filters the way the real one does: the scope, the repository and the tag. */
async function mountView(url: string, answer?: (target: URL) => KnowledgeList | undefined): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    const target = new URL(request.url, 'http://test.local')
    if (target.pathname === '/api/v1/knowledge') {
      const custom = answer?.(target)
      if (custom) return { body: custom }
      const scope = target.searchParams.get('scope') ?? ''
      const repo = target.searchParams.get('repository_id') ?? ''
      const tag = target.searchParams.get('tag') ?? ''
      const q = (target.searchParams.get('q') ?? '').toLowerCase()
      const items = everything.filter(
        (item) =>
          (scope === '' || item.scope === scope) &&
          (repo === '' || item.repository_id === repo) &&
          (tag === '' || item.tags.includes(tag)) &&
          (q === '' || item.name.includes(q)),
      )
      return { body: { items, tags: ['go', 'review'] } }
    }
    if (target.pathname === '/api/v1/repositories') {
      return { body: [repository('r1', 'acme/app'), repository('r2', 'acme/site')] }
    }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push(url)
  wrapper = mount(KnowledgeView, { attachTo: document.body, global: { plugins: [router], stubs: { RouterLink: RouterLinkStub } } })
  await flushPromises()
  return wrapper
}

const names = (view: VueWrapper): string[] => view.findAll('[data-test="knowledge-row"] th .primary').map((cell) => cell.text())
const lastKnowledgeRequest = (): URL =>
  new URL([...requests].reverse().find((r) => r.url.startsWith('/api/v1/knowledge'))!.url, 'http://test.local')

beforeEach(() => {
  clearErrors()
  setLocale('en')
  vi.useFakeTimers({ shouldAdvanceTime: true })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('KnowledgeView', () => {
  it('lists the skills of every scope with scope, tags, paths, CI job and version', async () => {
    const view = await mountView('/en-US/knowledge')
    expect(names(view)).toEqual(['go-style', 'broken', 'review'])
    expect(view.get('[data-test="knowledge-count"]').text()).toBe('3 entries')
    const rows = view.findAll('[data-test="knowledge-row"]')
    const first = rows[0]!
    expect(first.get('[data-test="knowledge-scope-badge"]').text()).toBe('acme/app')
    expect(first.get('[data-test="knowledge-tags"]').text()).toBe('go')
    expect(first.get('[data-test="knowledge-path"]').text()).toBe('internal/**/*.go')
    expect(first.text()).toContain('lint')
    expect(first.get('[data-test="knowledge-version"]').text()).toBe('3f9c1d2')
    expect(rows[2]!.get('[data-test="knowledge-scope-badge"]').text()).toBe('Global')
    expect(rows[2]!.get('[data-test="knowledge-version"]').text()).toBe('9a8b7c6')
  })

  it('explains the CI job column and the owner rules', async () => {
    const view = await mountView('/en-US/knowledge')
    const note = view.get('[data-test="knowledge-terms"]').text()
    expect(note).toContain('CI job')
    expect(note).toContain('Owner rules')
    expect(view.findAll('th').find((cell) => cell.text() === 'CI job')?.attributes('title')).toContain('enforces')
  })

  it('links to the source file at the indexed commit and marks a problem', async () => {
    const view = await mountView('/en-US/knowledge')
    const link = view.get('[data-test="knowledge-source"]')
    expect(link.attributes('href')).toBe('https://github.com/acme/app/blob/3f9c1d2a8b7e/.agents/skills/go-style/SKILL.md')
    expect(link.attributes('rel')).toContain('noopener')
    const broken = view.findAll('[data-test="knowledge-row"]')[1]!
    expect(broken.get('[data-test="knowledge-problem"]').text()).toBe('Problem')
    expect(broken.get('[data-test="knowledge-problem-text"]').text()).toBe('the file must start with a front matter block')
  })

  it('links only to GitHub and shows text from a repository as text', async () => {
    const hostile = skill('x', {
      description: '<img src=x onerror=alert(1)>',
      source_url: 'javascript:alert(1)',
      tags: ['<b>t</b>'],
    })
    const view = await mountView('/en-US/knowledge', () => ({ items: [hostile], tags: [] }))
    expect(view.find('[data-test="knowledge-source"]').exists()).toBe(false)
    expect(view.find('[href^="javascript"]').exists()).toBe(false)
    const row = view.get('[data-test="knowledge-row"]')
    expect(row.text()).toContain('<img src=x onerror=alert(1)>')
    expect(row.find('img').exists()).toBe(false)
    expect(row.find('b').exists()).toBe(false)
  })

  it('sends the filters of the URL to the server and shows them in the controls', async () => {
    const view = await mountView('/en-US/knowledge?q=go&scope=repository&repo=r1&tag=go')
    const url = lastKnowledgeRequest()
    expect(Object.fromEntries(url.searchParams)).toEqual({ q: 'go', scope: 'repository', repository_id: 'r1', tag: 'go' })
    expect((view.get('[data-test="knowledge-search"]').element as HTMLInputElement).value).toBe('go')
    expect((view.get('[data-test="knowledge-scope"]').element as HTMLSelectElement).value).toBe('repository')
    expect((view.get('[data-test="knowledge-repository"]').element as HTMLSelectElement).value).toBe('r1')
    expect((view.get('[data-test="knowledge-tag"]').element as HTMLSelectElement).value).toBe('go')
    expect(names(view)).toEqual(['go-style'])
  })

  it('writes a filter into the URL and asks again', async () => {
    const view = await mountView('/en-US/knowledge')
    await view.get('[data-test="knowledge-tag"]').setValue('review')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ tag: 'review' })
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(lastKnowledgeRequest().searchParams.get('tag')).toBe('review')
    expect(names(view)).toEqual(['review'])

    await view.get('[data-test="knowledge-scope"]').setValue('repository')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ scope: 'repository', tag: 'review' })
    await view.get('[data-test="knowledge-search"]').setValue('go')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'go', scope: 'repository', tag: 'review' })
  })

  it('sends one request for a burst of typing', async () => {
    const view = await mountView('/en-US/knowledge')
    const before = requests.filter((r) => r.url.startsWith('/api/v1/knowledge')).length
    const input = view.get('[data-test="knowledge-search"]')
    for (const text of ['g', 'go', 'go-']) {
      await input.setValue(text)
      await vi.advanceTimersByTimeAsync(50)
    }
    await vi.advanceTimersByTimeAsync(300)
    await flushPromises()
    expect(requests.filter((r) => r.url.startsWith('/api/v1/knowledge')).length).toBe(before + 1)
    expect(lastKnowledgeRequest().searchParams.get('q')).toBe('go-')
  })

  it('disables the repository filter for the global scope', async () => {
    const view = await mountView('/en-US/knowledge?scope=global&repo=r1')
    expect(view.get('[data-test="knowledge-repository"]').attributes('disabled')).toBeDefined()
    expect(lastKnowledgeRequest().searchParams.get('repository_id')).toBeNull()
  })

  it('disables the repository filter for the owner scope and names the repository of a skill', async () => {
    const owned = skill('widget-style', { scope: 'owner', repository_id: '', repository_name: 'widgets/widget' })
    const view = await mountView('/en-US/knowledge?scope=owner&repo=r1', () => ({ items: [owned], tags: [] }))
    expect(view.get('[data-test="knowledge-repository"]').attributes('disabled')).toBeDefined()
    expect(lastKnowledgeRequest().searchParams.get('scope')).toBe('owner')
    expect(lastKnowledgeRequest().searchParams.get('repository_id')).toBeNull()
    expect(view.get('[data-test="knowledge-scope-badge"]').text()).toBe('Owner, widgets/widget')
  })

  it('clears the filters and says when nothing matches', async () => {
    const view = await mountView('/en-US/knowledge?q=zzz')
    expect(view.get('[data-test="knowledge-empty"]').text()).toContain('No skill matches')
    await view.get('[data-test="clear-filters"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('lists a decision record with its number, status and a link to its page', async () => {
    const record: KnowledgeItem = {
      ...skill('ADR-0003'),
      kind: 'decision',
      id: 'rec-3',
      number: 3,
      title: 'Use a queue',
      status: 'accepted',
      description: 'Put a queue in front.',
      source_url: 'https://github.com/acme/app/blob/3f9c1d2a8b7e/docs/decisions/0003-use-a-queue.md',
    }
    const view = await mountView('/en-US/knowledge?kind=decision', () => ({ items: [record, { ...record, id: 'rec-4', name: 'ADR-0004', status: '', problem: '<b>no front matter</b>', duplicate: true }], tags: [] }))
    expect(new URL(requests.find((r) => r.url.startsWith('/api/v1/knowledge'))!.url, 'http://test.local').searchParams.get('kind')).toBe('decision')
    const rows = view.findAll('[data-test="knowledge-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0]!.findComponent(RouterLinkStub).props('to')).toBe('/en-US/knowledge/decisions/rec-3')
    expect(rows[0]!.text()).toContain('ADR-0003')
    expect(rows[0]!.text()).toContain('Accepted')
    expect(rows[0]!.text()).toContain('Use a queue')
    expect(rows[0]!.text()).toContain('Put a queue in front.')
    // A file that does not read is shown with its problem as text.
    expect(rows[1]!.get('[data-test="knowledge-problem-text"]').text()).toBe('<b>no front matter</b>')
    expect(rows[1]!.find('b').exists()).toBe(false)
    expect(rows[1]!.find('[data-test="knowledge-duplicate"]').exists()).toBe(true)
    // A tag belongs to a skill.
    expect(view.get('[data-test="knowledge-tag"]').attributes('disabled')).toBeDefined()
  })

  it('says when there is no skill at all and links to the configuration versions', async () => {
    const view = await mountView('/en-US/knowledge', () => ({ items: [], tags: [] }))
    expect(view.get('[data-test="knowledge-empty"]').text()).toContain('No skills yet')
    expect(view.findAllComponents(RouterLinkStub)[0]?.props('to')).toBe('/en-US/knowledge/config')
    expect(view.find('[data-test="knowledge-config-link"]').exists()).toBe(true)
  })
})
