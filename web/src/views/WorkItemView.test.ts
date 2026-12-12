import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import type { Card, PlanInfo, Run, WorkItem, WorkItemDetail } from '../api/types'
import { setLocale } from '../i18n'
import { confirmation } from '../lib/confirm'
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
    skills: [],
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

describe('WorkItemView naming', () => {
  it('shows the type and the branch of the change', async () => {
    server(item())
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="commit-type"]').text()).toBe('feat')
    expect(view.text()).toContain('feat/work-item-one')
  })

  it('shows the planned name before a branch exists', async () => {
    server(item({ branch: '', pr_number: 0, pr_url: '' }))
    const view = mountView()
    await flushPromises()
    expect(view.text()).toContain('feat/work-item-one')
  })
})

/** The title and the text of the first question, as the owner reads them. */
function questionText(confirm: { mock: { calls: unknown[][] } }): string {
  const request = confirm.mock.calls[0]?.[0] as { title: string; message: string }
  return `${request.title}\n${request.message}`
}

describe('WorkItemView cancel', () => {
  it('names every effect of the cancel in the confirm text', async () => {
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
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

    const text = questionText(confirm)
    expect(text).toContain('Cancel "Faster start"?')
    expect(text).toContain('This cannot be undone.')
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
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    server(item({ phase: 'ready', next_step: 'plan', branch: '', pr_number: 0, pr_url: '' }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="cancel"]').trigger('click')
    const text = questionText(confirm)
    expect(text).not.toContain('pull request')
    expect(text).not.toContain('branch')
    expect(text).not.toContain('slices')
  })

  it('cancels after the confirm', async () => {
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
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
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(false)
    const { requests } = server(item({ phase: 'cancelled' }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="cancel"]').exists()).toBe(false)
    expect(view.find('[data-test="cancel-delete"]').exists()).toBe(false)
    await view.get('[data-test="delete"]').trigger('click')
    expect(questionText(confirm)).toContain('The usage stays in the statistics.')
    expect(requests.some((r) => r.method === 'DELETE')).toBe(false)

    confirm.mockResolvedValue(true)
    await router.push('/en-US/work/wi1')
    await view.get('[data-test="delete"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual(['/api/v1/work-items/wi1'])
    expect(router.currentRoute.value.fullPath).toMatch(/\/work$/)
  })

  it('cancels and deletes in one action for an open item', async () => {
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    const { requests } = server(item(), () => ({ status: 202, body: item({ phase: 'cancelled', delete_requested: true }) }))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="delete"]').exists()).toBe(false)
    await view.get('[data-test="cancel-delete"]').trigger('click')
    await flushPromises()

    const text = questionText(confirm)
    expect(text).toContain('Cancel and delete "Faster start"?')
    expect(text).toContain('pull request #7 is closed')
    expect(text).toContain('It disappears from every list')
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual(['/api/v1/work-items/wi1?cancel=1'])
    expect(errors).toHaveLength(0)
  })

  it('shows the error of a refused delete and stays', async () => {
    vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
    server(item({ phase: 'done' }),() => ({ status: 409, body: { error: 'open work items wait for this one, cancel them first' } }))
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

const planInfo: PlanInfo = {
  round: 1,
  state: 'proposed',
  summary: 'Two slices.',
  base_sha: 'abc',
  edited: false,
  comment: '',
  created_at: '2026-12-08T08:00:00Z',
  decided_at: null,
  concept_state: 'none',
  concept_stale: false,
  plan: '## Plan',
  slices: [],
}

const someRun: Run = {
  id: 'run1',
  work_item_id: 'wi1',
  step: 'implement',
  device_id: 'd1',
  device_name: 'studio',
  session_id: 's1',
  model: 'claude-sonnet-5-5',
  effort: 'medium',
  model_used: '',
  config_commit: '',
  status: 'succeeded',
  started_at: '2026-12-01T01:00:00Z',
  finished_at: '2026-12-01T01:10:00Z',
  usage,
  context_tokens: 0,
  result: {},
  error: '',
}

const gateCard: Card = {
  id: 'c1',
  work_item_id: 'wi1',
  work_item_title: 'Faster start',
  repository_name: 'acme/app',
  reason: 'plan_gate',
  question: 'round 1',
  answer: null,
  opened_at: '2026-12-08T08:00:00Z',
  answered_at: null,
  withdrawn_at: null,
}

function tabNames(view: VueWrapper): string[] {
  return view.findAll('[role="tab"]').map((tab) => tab.attributes('data-tab') ?? '')
}

function selected(view: VueWrapper): string {
  return view.get('[role="tab"][aria-selected="true"]').attributes('data-tab') ?? ''
}

describe('WorkItemView timeline texts of the server', () => {
  const planned = {
    at: '2026-12-08T08:00:00Z',
    event: 'planned',
    sha: '',
    reason: 'owner called: plan round 1 of 3, 1 slices: One slice adds a red colour mode.',
    msg: {
      key: 'audit.ownerCalled',
      params: {
        card: {
          key: 'card.planRound',
          params: { round: 1, max: 3, slices: 1, summary: 'Eine Ansicht bekommt einen roten Modus.' },
        },
      },
    },
  }
  const old = { at: '2026-12-08T07:00:00Z', event: 'something_new', sha: '', reason: 'old row, English only' }

  afterEach(() => setLocale('en'))

  async function timeline(locale: string): Promise<string[]> {
    setLocale(locale)
    server(item({ audit: [planned, old] }))
    const view = mountView()
    await router.push('/?tab=history')
    await flushPromises()
    return view.findAll('[data-test="audit-reason"]').map((p) => p.text())
  }

  it('renders the message in the language of the app', async () => {
    expect((await timeline('de-DE'))[0]).toBe(
      'Du wirst gebraucht: Planrunde 1 von 3, ein Teil: Eine Ansicht bekommt einen roten Modus.',
    )
    wrapper?.unmount()
    expect((await timeline('en-US'))[0]).toBe(
      'Owner called: Plan round 1 of 3, one slice: Eine Ansicht bekommt einen roten Modus.',
    )
  })

  it('shows the stored text of a row without a message', async () => {
    expect((await timeline('de-DE'))[1]).toBe('old row, English only')
  })

  it('translates the name of the event and keeps one it does not know', async () => {
    setLocale('de-DE')
    server(item({ audit: [planned, old] }))
    const view = mountView()
    await router.push('/?tab=history')
    await flushPromises()
    const names = view.findAll('.timeline li strong').map((s) => s.text())
    expect(names).toContain('Geplant')
    expect(names).toContain('something_new')
  })
})

describe('WorkItemView summary of a slice', () => {
  it('shows the summary on the overview, above the text that goes to GitHub', async () => {
    server(item({ summary: 'Eine Ansicht bekommt einen roten Modus.' }))
    const view = mountView()
    await flushPromises()
    expect(view.get('[data-test="item-summary"]').text()).toBe('Eine Ansicht bekommt einen roten Modus.')
    expect(view.text()).toContain('Goes to GitHub, in English')
  })

  it('lists the skills named for the change, and nothing without them', async () => {
    server(item({ skills: ['repo:api', 'global:review'] }))
    const view = mountView()
    await flushPromises()
    expect(view.get('[data-test="item-skills"]').text()).toContain('repo:api')
    expect(view.get('[data-test="item-skills"]').text()).toContain('global:review')
  })

  it('shows no skill list for an item without skills', async () => {
    server(item({}))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="item-skills"]').exists()).toBe(false)
  })

  it('shows nothing extra for an item without a summary', async () => {
    server(item({}))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="item-summary"]').exists()).toBe(false)
    expect(view.text()).not.toContain('Goes to GitHub')
  })

  it('shows the repositories the plan reads and who chose each one', async () => {
    server(
      item({
        plan_references: [
          { repository: 'acme/auth', why: 'built passkey login', source: 'owner' },
          { repository: 'acme/web', why: 'earlier work: Passkeys', source: 'earlier' },
        ],
        plan_references_editable: false,
      }),
    )
    const view = mountView()
    await flushPromises()
    const block = view.get('[data-test="plan-references"]')
    const sources = block.findAll('[data-test="plan-reference-source"]').map((badge) => badge.text())
    expect(sources).toEqual(['Named by you', 'Picked from earlier work'])
    expect(block.text()).toContain('acme/auth')
    // Nothing can be removed once a session started.
    expect(block.find('[data-test="plan-reference-remove"]').exists()).toBe(false)
  })

  it('shows no reference block for an item without plan references', async () => {
    server(item({}))
    const view = mountView()
    await flushPromises()
    expect(view.find('[data-test="plan-references"]').exists()).toBe(false)
  })

  it('removes a reference the owner named while the item has not started', async () => {
    const named = item({
      plan_references: [
        { repository: 'acme/auth', why: 'x', source: 'owner' },
        { repository: 'acme/web', why: 'y', source: 'owner' },
      ],
      plan_references_editable: true,
    })
    const { requests } = stubFetch((request) => {
      if (request.method === 'PUT' && request.url === '/api/v1/work-items/wi1/plan-references') {
        return { body: { ...named, plan_references: [{ repository: 'acme/web', why: 'y', source: 'owner' }] } }
      }
      return { body: named }
    })
    const view = mountView()
    await flushPromises()
    // Only the references the owner named can be removed, and the one that stays is sent back.
    await view.findAll('[data-test="plan-reference-remove"]')[0]!.trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')
    expect(put?.body).toEqual({ plan_references: [{ repository: 'acme/web', why: 'y' }] })
    expect(view.findAll('[data-test="plan-reference-source"]')).toHaveLength(1)
  })
})

describe('WorkItemView tabs', () => {
  it('offers only the tabs that have content', async () => {
    server(item({ phase: 'ready', next_step: 'implement', plan: null, runs: [] }))
    const view = mountView()
    await flushPromises()
    expect(tabNames(view)).toEqual(['overview', 'history'])
    expect(selected(view)).toBe('overview')
  })

  it('offers plan and runs when there is a plan and a run', async () => {
    server(item({ plan: { ...planInfo, state: 'approved' }, runs: [someRun] }))
    const view = mountView()
    await flushPromises()
    expect(tabNames(view)).toEqual(['overview', 'plan', 'runs', 'history'])
  })

  it('opens the plan tab while the plan gate is open', async () => {
    server(item({ phase: 'waiting_owner', next_step: 'plan', card_reason: 'plan_gate', plan: planInfo, cards: [gateCard] }))
    const view = mountView()
    await flushPromises()
    expect(selected(view)).toBe('plan')
    expect(view.find('[data-test="plan-gate"]').exists()).toBe(true)
    expect(view.find('[data-test="plan-call"]').exists()).toBe(true)
  })

  it('keeps the edit of a plan across a tab switch and a refresh', async () => {
    const { requests } = server(item({ phase: 'waiting_owner', next_step: 'plan', card_reason: 'plan_gate', plan: planInfo, cards: [gateCard] }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-test="plan-edit"]').trigger('click')
    await view.get('#plan-text').setValue('My edited plan')
    await view.get('[data-test="plan-send-back"]').trigger('click')
    await view.get('#plan-comment').setValue('Please split it')

    await view.get('[data-tab="overview"]').trigger('click')
    await flushPromises()
    expect(selected(view)).toBe('overview')
    await view.get('[data-tab="plan"]').trigger('click')
    await flushPromises()
    expect(selected(view)).toBe('plan')
    expect((view.get('#plan-text').element as HTMLTextAreaElement).value).toBe('My edited plan')
    expect((view.get('#plan-comment').element as HTMLTextAreaElement).value).toBe('Please split it')

    // The poll replaces the item with the same round. The draft stays.
    const loads = requests.filter((r) => r.method === 'GET').length
    window.dispatchEvent(new Event('focus'))
    await flushPromises()
    expect(requests.filter((r) => r.method === 'GET').length).toBeGreaterThan(loads)
    expect((view.get('#plan-text').element as HTMLTextAreaElement).value).toBe('My edited plan')
    expect((view.get('#plan-comment').element as HTMLTextAreaElement).value).toBe('Please split it')
  })

  it('shows the card text and a note when a plan gate card has no plan', async () => {
    server(item({ phase: 'waiting_owner', next_step: 'plan', card_reason: 'plan_gate', plan: null, cards: [gateCard] }))
    const view = mountView()
    await flushPromises()
    const note = view.get('[data-test="plan-missing"]')
    expect(note.text()).toContain('the plan is missing')
    expect(note.text()).toContain('round 1')
    expect(view.find('[data-test="open-plan"]').exists()).toBe(false)
    expect(selected(view)).toBe('overview')
  })

  it('reads the tab from the URL and writes it back on a click', async () => {
    server(item({ runs: [someRun] }))
    const view = mountView()
    await router.push('/en-US/work/wi1?tab=runs')
    await flushPromises()
    expect(selected(view)).toBe('runs')
    expect(view.find('[data-test="runs"]').exists()).toBe(true)
    expect(view.get('[data-test="runs"]').text()).toContain('claude-sonnet-5-5, medium')

    await view.get('[data-tab="history"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.query.tab).toBe('history')
    expect(selected(view)).toBe('history')
  })

  it('shows the short configuration commit of a run, and nothing for a run without one', async () => {
    const withConfig: Run = { ...someRun, id: 'run2', config_commit: '3f9a1c2e8b7d4a6f5e0c9b8a7d6e5f4a3b2c1d0e' }
    server(item({ runs: [someRun, withConfig] }))
    const view = mountView()
    await router.push('/en-US/work/wi1?tab=runs')
    await flushPromises()
    const marks = view.findAll('[data-test="run-config-commit"]')
    expect(marks).toHaveLength(1)
    expect(marks[0]?.text()).toBe('Configuration 3f9a1c2')
    expect(marks[0]?.attributes('title')).toBe(withConfig.config_commit)
  })

  it('falls back to the default for a tab that is not offered', async () => {
    server(item({ runs: [] }))
    const view = mountView()
    await router.push('/en-US/work/wi1?tab=runs')
    await flushPromises()
    expect(selected(view)).toBe('overview')
  })

  it('moves with the arrow keys, Home and End and keeps the focus on the tab', async () => {
    server(item({ plan: { ...planInfo, state: 'approved' }, runs: [someRun] }))
    const view = mountView()
    await flushPromises()
    await view.get('[data-tab="overview"]').trigger('keydown', { key: 'ArrowRight' })
    await flushPromises()
    expect(selected(view)).toBe('plan')
    expect(document.activeElement?.getAttribute('data-tab')).toBe('plan')

    await view.get('[data-tab="plan"]').trigger('keydown', { key: 'End' })
    await flushPromises()
    expect(selected(view)).toBe('history')

    // The row wraps around.
    await view.get('[data-tab="history"]').trigger('keydown', { key: 'ArrowRight' })
    await flushPromises()
    expect(selected(view)).toBe('overview')
    await view.get('[data-tab="overview"]').trigger('keydown', { key: 'ArrowLeft' })
    await flushPromises()
    expect(selected(view)).toBe('history')
    await view.get('[data-tab="history"]').trigger('keydown', { key: 'Home' })
    await flushPromises()
    expect(selected(view)).toBe('overview')
  })

  it('has one tab in the tab order and links the panel to its tab', async () => {
    server(item({ runs: [someRun] }))
    const view = mountView()
    await flushPromises()
    const tabs = view.findAll('[role="tab"]')
    expect(tabs.filter((tab) => tab.attributes('tabindex') === '0')).toHaveLength(1)
    expect(view.find('[role="tablist"]').exists()).toBe(true)
    const panel = view.get('[role="tabpanel"]')
    expect(panel.attributes('aria-labelledby')).toBe('item-tab-overview')
  })

  it('shows the pipeline line in the header on every tab', async () => {
    server(item({ runs: [someRun] }))
    const view = mountView()
    await router.push('/en-US/work/wi1?tab=history')
    await flushPromises()
    expect(view.get('[data-test="pipeline"]').findAll('li')).toHaveLength(4)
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
    const confirm = vi.spyOn(confirmation, 'ask').mockResolvedValue(true)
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
