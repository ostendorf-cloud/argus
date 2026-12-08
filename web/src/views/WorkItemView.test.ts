import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { WorkItem, WorkItemDetail } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import WorkItemView from './WorkItemView.vue'

const usage = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  estimated_cost_usd: 0,
  wall_seconds: 0,
  cost_kind: 'reported' as const,
}

const limits = {
  max_changed_lines: 500,
  max_context_tokens: 150000,
  max_rework_rounds: 3,
  max_attempts: 3,
  max_ci_reruns: 2,
  max_plan_rounds: 3,
}

function slice(id: string, phase: string): WorkItem {
  return { ...item({ id, title: `Slice ${id}`, phase, parent_id: 'wi1', branch: `feat/slice-${id}`, pr_number: id === 's2' ? 8 : 0 }) }
}

function item(fields: Partial<WorkItemDetail> = {}): WorkItemDetail {
  return {
    id: 'wi1',
    repository_id: 'r1',
    repository_name: 'acme/app',
    title: 'Faster start',
    priority: 1,
    phase: 'waiting_ci',
    next_step: 'precheck',
    rework_rounds: 0,
    attempts: 1,
    paused: false,
    head_sha: 'abc',
    branch: 'feat/work-item-one',
    commit_type: 'feat',
    branch_slug: 'work-item-one',
    pr_number: 7,
    pr_url: 'https://github.com/acme/app/pull/7',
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
    body: 'Do it.',
    planned_paths: [],
    generated_paths: [],
    feedback: '',
    limits,
    runs: [],
    cards: [],
    audit: [],
    plan: null,
    children: [],
    parent: null,
    depends_on: [],
    ...fields,
  }
}

let wrapper: VueWrapper | null = null
let router: Router

function mountView(): VueWrapper {
  router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:pathMatch(.*)*', component: { template: '<div />' } }],
  })
  wrapper = mount(WorkItemView, { props: { id: 'wi1' }, attachTo: document.body, global: { plugins: [router] } })
  return wrapper
}

function server(current: WorkItemDetail, onDelete?: (request: Recorded) => Reply) {
  return stubFetch((request) => {
    if (request.method === 'GET' && request.url === '/api/v1/work-items/wi1') return { body: current }
    if (request.method === 'DELETE' && request.url.startsWith('/api/v1/work-items/wi1')) {
      return onDelete ? onDelete(request) : { status: 204 }
    }
    if (request.method === 'POST' && request.url === '/api/v1/work-items/wi1/cancel') {
      return { body: { ...current, phase: 'cancelled' } }
    }
    return { status: 404, body: { error: 'not found' } }
  })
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

describe('WorkItemView cancel', () => {
  it('names every effect of the cancel in the confirm text', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const { requests } = server(
      item({
        phase: 'waiting_children',
        card_reason: 'question',
        children_total: 3,
        children: [slice('s1', 'done'), slice('s2', 'running'), slice('s3', 'ready')],
      }),
    )
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="cancel"]').trigger('click')

    const text = String(confirm.mock.calls[0]?.[0])
    expect(text).toContain('Cancel "Faster start"?')
    expect(text).toContain('A running session is stopped and its clone is removed.')
    expect(text).toContain('pull request #7 is closed')
    expect(text).toContain('branch feat/work-item-one is deleted')
    expect(text).toContain('open question is closed')
    expect(text).toContain('Open slices cancelled with it: 2.')
    expect(text).toContain('Slice "Slice s2": its pull request #8 is closed.')
    expect(text).toContain('Slice "Slice s2": its branch feat/slice-s2 is deleted.')
    expect(text).toContain('Slice "Slice s3": its branch feat/slice-s3 is deleted.')
    // A finished slice has nothing left to clean up.
    expect(text).not.toContain('Slice s1')
    expect(requests.some((r) => r.method === 'POST')).toBe(false)
  })

  it('leaves out what does not apply', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    server(item({ phase: 'ready', next_step: 'plan', branch: '', pr_number: 0, pr_url: '' }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="cancel"]').trigger('click')
    const text = String(confirm.mock.calls[0]?.[0])
    expect(text).not.toContain('pull request')
    expect(text).not.toContain('branch')
    expect(text).not.toContain('slices')
  })

  it('cancels after the confirm', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { requests } = server(item())
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="cancel"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST').map((r) => r.url)).toEqual(['/api/v1/work-items/wi1/cancel'])
  })
})

describe('WorkItemView delete', () => {
  it('offers delete only for a finished item and asks first', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false)
    const { requests } = server(item({ phase: 'cancelled' }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="cancel"]').exists()).toBe(false)
    expect(view.find('[data-test="cancel-delete"]').exists()).toBe(false)
    await view.get('[data-test="delete"]').trigger('click')
    expect(String(confirm.mock.calls[0]?.[0])).toContain('The usage stays in the statistics.')
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)

    confirm.mockReturnValue(true)
    await router.push('/en-US/work/wi1')
    await view.get('[data-test="delete"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual(['/api/v1/work-items/wi1'])
    expect(router.currentRoute.value.fullPath).toMatch(/\/work$/)
  })

  it('cancels and deletes in one action for an open item', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { requests } = server(item(), () => ({ status: 202, body: item({ phase: 'cancelled', delete_requested: true }) }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="delete"]').exists()).toBe(false)
    await view.get('[data-test="cancel-delete"]').trigger('click')
    await flushPromises()

    const text = String(confirm.mock.calls[0]?.[0])
    expect(text).toContain('Cancel and delete "Faster start"?')
    expect(text).toContain('pull request #7 is closed')
    expect(text).toContain('It disappears from every list')
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual(['/api/v1/work-items/wi1?cancel=1'])
    expect(errors).toHaveLength(0)
  })

  it('shows the error of a refused delete and stays', async () => {
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    server(item({ phase: 'done' }), () => ({ status: 409, body: { error: 'open work items wait for this one, cancel them first' } }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="delete"]').trigger('click')
    await flushPromises()
    expect(errors.length).toBeGreaterThan(0)
    expect(view.text()).toContain('Faster start')
  })

  it('hides the actions and shows a badge while the delete waits for the cleanup', async () => {
    server(item({ phase: 'cancelled', cleanup_pending: true, delete_requested: true }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="deleting"]').exists()).toBe(true)
    expect(view.find('[data-test="delete"]').exists()).toBe(false)
  })

  it('shows the cleanup of a cancel and does not offer the delete meanwhile', async () => {
    server(item({ phase: 'cancelled', cleanup_pending: true }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="cleaning-up"]').exists()).toBe(true)
    expect(view.get('[data-test="delete"]').attributes('disabled')).toBeDefined()
  })
})

describe('WorkItemView failed cleanup', () => {
  const failed = (): WorkItemDetail => item({ phase: 'cancelled', cleanup_failed: true })

  it('shows what is left with links to GitHub and retries the cleanup', async () => {
    const { requests } = stubFetch((request) => {
      if (request.method === 'POST' && request.url === '/api/v1/work-items/wi1/cleanup/retry') {
        return { body: item({ phase: 'cancelled', cleanup_pending: true }) }
      }
      return { body: failed() }
    })
    const view = mountView()
    await flushPromises()
    const section = view.get('[data-test="cleanup-failed"]')
    const links = section.findAll('a').map((a) => a.attributes('href'))
    expect(links).toEqual(['https://github.com/acme/app/pull/7', 'https://github.com/acme/app/tree/feat/work-item-one'])
    await view.get('[data-test="retry-cleanup"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'POST').map((r) => r.url)).toEqual([
      '/api/v1/work-items/wi1/cleanup/retry',
    ])
  })

  it('sends force only after the dialog named the leftover', async () => {
    const confirm = vi.spyOn(window, 'confirm').mockReturnValue(true)
    const { requests } = server(failed())
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="delete"]').trigger('click')
    await flushPromises()
    // No browser confirm and no request yet: the dialog asks.
    expect(confirm).not.toHaveBeenCalled()
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)
    const dialog = view.get('[data-test="force-dialog"]')
    expect(dialog.text()).toContain('Pull request #7 on GitHub')
    expect(dialog.text()).toContain('Branch feat/work-item-one on GitHub')

    await view.get('[data-test="force-delete"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual([
      '/api/v1/work-items/wi1?force=1',
    ])
  })
})
