import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { Repository, WorkItem } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors } from '../state'
import { stubFetch, type Recorded } from '../test/fetch'
import WorkView from './WorkView.vue'

const usage = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  estimated_cost_usd: 0,
  wall_seconds: 0,
  cost_kind: 'reported' as const,
}

function item(id: string, fields: Partial<WorkItem> = {}): WorkItem {
  return {
    id,
    repository_id: 'r1',
    repository_name: 'acme/app',
    title: `Title ${id}`,
    priority: 1,
    phase: 'ready',
    next_step: 'implement',
    rework_rounds: 0,
    attempts: 0,
    paused: false,
    head_sha: '',
    branch: '',
    commit_type: 'feat',
    branch_slug: '',
    pr_number: 0,
    pr_url: '',
    card_reason: '',
    created_at: '2026-12-01T00:00:00Z',
    started_at: null,
    parent_id: '',
    plan_rounds: 0,
    waits_for: [],
    children_total: 0,
    children_done: 0,
    usage,
    cleanup_pending: false,
    cleanup_failed: false,
    delete_requested: false,
    ...fields,
  }
}

const open: WorkItem[] = [
  item('a', { title: 'Send a web push', phase: 'running' }),
  item('b', { title: 'Fix the login', repository_id: 'r2', repository_name: 'acme/site', phase: 'waiting_owner', card_reason: 'question', commit_type: 'fix' }),
  item('c', { title: 'Queued slice', parent_id: 'a' }),
]
const finished: WorkItem = item('d', { title: 'Old work', phase: 'done', repository_id: 'r2', repository_name: 'acme/site' })

const repositories: Repository[] = []

let wrapper: VueWrapper | null = null
let router: Router
let requests: Recorded[]

async function mountView(url: string): Promise<VueWrapper> {
  const stub = stubFetch((request) => {
    const target = new URL(request.url, 'http://test.local')
    if (target.pathname === '/api/v1/work-items') {
      return { body: target.searchParams.get('state') === 'all' ? [...open, finished] : open }
    }
    if (target.pathname === '/api/v1/repositories') return { body: repositories }
    return { status: 404, body: { error: 'not found' } }
  })
  requests = stub.requests
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  await router.push(url)
  wrapper = mount(WorkView, { attachTo: document.body, global: { plugins: [router] } })
  await flushPromises()
  return wrapper
}

function titles(view: VueWrapper): string[] {
  return view.findAll('tbody th a').map((link) => link.text())
}

beforeEach(() => {
  clearErrors()
  setLocale('en')
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('WorkView filters', () => {
  it('shows every open item without a query', async () => {
    const view = await mountView('/en-US/work')
    expect(titles(view)).toEqual(['Send a web push', 'Fix the login', 'Queued slice'])
    expect(view.get('[data-test="count"]').text()).toBe('3 work items')
  })

  it('reads the filters from the URL', async () => {
    const view = await mountView('/en-US/work?repo=r2&q=LOGIN')
    expect(titles(view)).toEqual(['Fix the login'])
    expect(view.get('[data-test="count"]').text()).toBe('Showing 1 of 3')
    expect((view.get('#wf-repo').element as HTMLSelectElement).value).toBe('r2')
    expect((view.get('#wf-q').element as HTMLInputElement).value).toBe('LOGIN')
  })

  it('writes a changed filter to the URL and keeps the locale', async () => {
    const view = await mountView('/de-DE/work')
    await view.get('#wf-state').setValue('needs_me')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/de-DE/work')
    expect(router.currentRoute.value.query).toEqual({ state: 'needs_me' })
    expect(titles(view)).toEqual(['Fix the login'])
  })

  it('writes the search text and the type to the URL', async () => {
    const view = await mountView('/en-US/work')
    await view.get('#wf-q').setValue('push')
    await flushPromises()
    await view.get('#wf-type').setValue('feat')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ q: 'push', type: 'feat' })
    expect(titles(view)).toEqual(['Send a web push'])
  })

  it('hides slices on request', async () => {
    const view = await mountView('/en-US/work')
    await view.get('input[type="checkbox"]').setValue(true)
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ top: '1' })
    expect(titles(view)).toEqual(['Send a web push', 'Fix the login'])
  })

  it('offers only repositories and types that have items', async () => {
    const view = await mountView('/en-US/work')
    const repos = view.findAll('#wf-repo option').map((option) => option.text())
    expect(repos).toEqual(['All repositories', 'acme/app', 'acme/site'])
    const types = view.findAll('#wf-type option').map((option) => option.text())
    expect(types).toEqual(['All types', 'feat', 'fix'])
  })

  it('loads the full list for a finished state', async () => {
    const view = await mountView('/en-US/work')
    await view.get('#wf-state').setValue('done')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({ state: 'done', all: '1' })
    expect(requests.some((request) => request.url.includes('state=all'))).toBe(true)
    expect(titles(view)).toEqual(['Old work'])
  })

  it('shows the open list again when "open" is clicked while a finished state is set', async () => {
    const view = await mountView('/en-US/work?state=done&all=1')
    expect(titles(view)).toEqual(['Old work'])
    await view.get('.segmented button').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
    expect(titles(view)).toHaveLength(3)
  })

  it('orders the list with the items that need me first', async () => {
    const view = await mountView('/en-US/work?sort=needs_me')
    expect(titles(view)).toEqual(['Fix the login', 'Send a web push', 'Queued slice'])
  })

  it('clears the filters and keeps the locale', async () => {
    const view = await mountView('/de-DE/work?repo=r2&q=push&type=fix')
    await view.get('[data-test="clear-filters"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/de-DE/work')
    expect(router.currentRoute.value.query).toEqual({})
    expect(titles(view)).toHaveLength(3)
    expect((view.get('#wf-q').element as HTMLInputElement).value).toBe('')
  })

  it('says so when no item matches and offers to clear the filters', async () => {
    const view = await mountView('/en-US/work?q=nothing')
    expect(view.find('table').exists()).toBe(false)
    expect(view.text()).toContain('No work item matches the filters')
    expect(view.get('[data-test="count"]').text()).toBe('Showing 0 of 3')
    await view.get('[data-test="clear-filters-empty"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query).toEqual({})
    expect(titles(view)).toHaveLength(3)
  })

  it('labels every control', async () => {
    const view = await mountView('/en-US/work')
    for (const id of ['wf-q', 'wf-repo', 'wf-state', 'wf-type', 'wf-sort']) {
      expect(view.find(`label[for="${id}"]`).exists()).toBe(true)
    }
  })

  it('badges a done item with open proposals and finds it under "needs me"', async () => {
    const proposed = item('e', { title: 'Done with proposals', phase: 'done', open_proposals: 2 })
    open.push(proposed)
    try {
      const view = await mountView('/en-US/work?state=needs_me')
      expect(titles(view)).toEqual(['Fix the login', 'Done with proposals'])
      const badges = view.findAll('[data-test="proposals-badge"]')
      expect(badges).toHaveLength(1)
      expect(badges[0]!.text()).toBe('2 proposals open')
    } finally {
      open.pop()
    }
  })
})
