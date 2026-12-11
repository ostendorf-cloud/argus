import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Card, Run, WorkItem, WorkItemDetail } from '../api/types'
import { eventLabel } from '../lib/servertext'
import { reasonLabel, reasonTone, runLabel, runTone, stateGroup, statusText, stepLabel } from '../lib/status'
import { clearErrors } from '../state'
import { stubFetch } from '../test/fetch'
import InboxView from './InboxView.vue'
import WorkItemView from './WorkItemView.vue'
import WorkView from './WorkView.vue'

// A value the server sends and this version of the app does not know must show as readable
// text. It must never break the page.
const usage = {
  input_tokens: 0, output_tokens: 0, cache_read_tokens: 0, cache_creation_tokens: 0,
  estimated_cost_usd: 0, wall_seconds: 0, cost_kind: 'reported' as const,
}
const limits = { max_changed_lines: 500, max_context_tokens: 150000, max_rework_rounds: 3, max_attempts: 3, max_ci_reruns: 2, max_plan_rounds: 3 }

const item = (fields: Partial<WorkItemDetail> = {}): WorkItemDetail => ({
  id: 'wi1', repository_id: 'r1', repository_name: 'acme/app', title: 'Unknown things', priority: 1,
  phase: 'quantum_pending', next_step: 'teleport', rework_rounds: 0, attempts: 1, paused: false, head_sha: '',
  branch: '', commit_type: 'feat', branch_slug: '', pr_number: 0, pr_url: '', card_reason: 'solar_flare',
  created_at: '2026-12-01T00:00:00Z', started_at: null, parent_id: '', plan_rounds: 0, waits_for: [],
  children_total: 0, children_done: 0, usage, cleanup_pending: false, cleanup_failed: false,
  delete_requested: false, body: 'Text.', planned_paths: [], generated_paths: [], skills: [], feedback: '',
  limits, runs: [], cards: [], audit: [], plan: null, children: [], parent: null, depends_on: [],
  ...fields,
})

const unknownRun = (): Run =>
  ({
    id: 'run1', work_item_id: 'wi1', step: 'teleport', device_id: 'd', device_name: 'studio', session_id: 's',
    model: '', effort: '', model_used: '', config_commit: '', status: 'vaporised',
    started_at: '2026-12-01T01:00:00Z', finished_at: '2026-12-01T01:05:00Z', usage, context_tokens: 0,
    result: {}, error: '',
  }) as Run

let wrapper: VueWrapper | null = null
beforeEach(() => clearErrors())
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('helpers with unknown values', () => {
  it('give the value back as text', () => {
    expect(stepLabel('teleport')).toBe('teleport')
    expect(reasonLabel('solar_flare')).toBe('solar_flare')
    expect(runLabel('vaporised')).toBe('vaporised')
    expect(runTone('vaporised')).toBe('neutral')
    expect(reasonTone('solar_flare')).toBe('warn')
    expect(stateGroup('quantum_pending')).toBe('waiting')
    expect(eventLabel('something:new')).toBe('something:new')
  })

  it('build a status from an unknown phase', () => {
    expect(statusText({ phase: 'quantum_pending', next_step: 'teleport', card_reason: '' })).toBe('quantum_pending, teleport')
    expect(statusText({ phase: 'waiting_owner', next_step: '', card_reason: 'solar_flare' })).toContain('solar_flare')
    expect(statusText({ phase: '', next_step: '', card_reason: '' })).toBe('')
  })

  it('do not take a name of Object for a key', () => {
    expect(stepLabel('constructor')).toBe('constructor')
    expect(reasonLabel('toString')).toBe('toString')
  })
})

describe('pages with unknown values', () => {
  it('the inbox shows a card with an unknown reason', async () => {
    const card: Card = {
      id: 'c1', work_item_id: 'wi1', work_item_title: 'Unknown things', repository_name: 'acme/app',
      reason: 'solar_flare', question: 'What now?', answer: null, opened_at: '2026-12-07T10:00:00Z',
      answered_at: null, withdrawn_at: null,
    }
    stubFetch(() => ({ body: [card] }))
    wrapper = mount(InboxView, { attachTo: document.body, global: { components: { RouterLink: RouterLinkStub } } })
    await flushPromises()
    expect(wrapper.text()).toContain('solar_flare')
    expect(wrapper.text()).toContain('What now?')
    expect(wrapper.find('[data-test="load-failed"]').exists()).toBe(false)
  })

  it('the work list shows an item with an unknown phase, step and reason', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const row: WorkItem = item()
    stubFetch((request) => (request.url.startsWith('/api/v1/work-items') ? { body: [row] } : { body: [] }))
    wrapper = mount(WorkView, { attachTo: document.body, global: { plugins: [router] } })
    await flushPromises()
    expect(wrapper.text()).toContain('Unknown things')
    expect(wrapper.text()).toContain('quantum_pending')
  })

  it('the work item page shows an unknown phase, run status, step and audit event', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:p(.*)*', component: { render: () => null } }] })
    await router.push('/?tab=runs')
    const detail = item({
      runs: [unknownRun()],
      audit: [{ at: '2026-12-01T02:00:00Z', event: 'something:new', sha: '', reason: 'for a reason' }],
    })
    stubFetch(() => ({ body: detail }))
    wrapper = mount(WorkItemView, { props: { id: 'wi1' }, attachTo: document.body, global: { plugins: [router] } })
    await flushPromises()
    expect(wrapper.text()).toContain('Unknown things')
    expect(wrapper.text()).toContain('quantum_pending')
    expect(wrapper.text()).toContain('vaporised')
    expect(wrapper.text()).toContain('teleport')
    await router.push('/?tab=history')
    await flushPromises()
    expect(wrapper.text()).toContain('something:new')
  })
})
