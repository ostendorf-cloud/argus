import { flushPromises, mount, RouterLinkStub, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { PlanInfo, Slice, WorkItemDetail } from '../api/types'
import { clearErrors, errors } from '../state'
import { stubFetch, type Recorded, type Reply } from '../test/fetch'
import PlanGate from './PlanGate.vue'

const usage = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  estimated_cost_usd: 0,
  wall_seconds: 0,
  cost_kind: 'unknown' as const,
}

function slice(key: string, fields: Partial<Slice> = {}): Slice {
  return {
    key,
    type: 'feat',
    branch: `work-${key}`,
    title: `Slice ${key}`,
    description: `Build ${key}.`,
    acceptance: [`${key} works`, 'tests pass'],
    depends_on: [],
    estimated_lines: 300,
    planned_paths: [`internal/${key}`],
    generated_paths: [],
    ...fields,
  }
}

function planInfo(fields: Partial<PlanInfo> = {}): PlanInfo {
  return {
    round: 1,
    state: 'proposed',
    summary: 'Two slices.',
    base_sha: 'abc',
    edited: false,
    comment: '',
    created_at: '2026-12-08T08:00:00Z',
    decided_at: null,
    plan: 'The **plan** text.',
    slices: [slice('a'), slice('b', { depends_on: ['a'] })],
    concept_state: 'none',
    concept_stale: false,
    ...fields,
  }
}

function item(plan: PlanInfo | null, fields: Partial<WorkItemDetail> = {}): WorkItemDetail {
  return {
    id: 'wi-1',
    repository_id: 'r1',
    repository_name: 'acme/app',
    title: 'Make it faster',
    priority: 1,
    phase: 'waiting_owner',
    next_step: 'plan',
    rework_rounds: 0,
    attempts: 0,
    paused: false,
    head_sha: '',
    branch: '',
    commit_type: '',
    branch_slug: '',
    pr_number: 0,
    pr_url: '',
    card_reason: 'plan_gate',
    created_at: '2026-12-08T07:00:00Z',
    started_at: null,
    parent_id: '',
    plan_rounds: 1,
    waits_for: [],
    children_total: 0,
    children_done: 0,
    usage,
    cleanup_pending: false,
    cleanup_failed: false,
    delete_requested: false,
    body: 'The idea.',
    planned_paths: [],
    generated_paths: [],
    skills: [],
    feedback: '',
    limits: { max_changed_lines: 5000, max_context_tokens: 150000, max_rework_rounds: 5, max_attempts: 3, max_ci_reruns: 1, max_plan_rounds: 3 },
    runs: [],
    cards: [],
    audit: [],
    plan,
    children: [],
    parent: null,
    depends_on: [],
    ...fields,
  }
}

const OLD = '# Concept\n\nGoal one.\n\nGoal two.\n'
const NEW = '# Concept\n\nGoal one.\n\nGoal three.\n\nGoal four.\n'

function withConcept(fields: Partial<PlanInfo> = {}): PlanInfo {
  return planInfo({
    concept_state: 'proposed',
    concept_change: { reason: 'The idea adds goal three and four.', text: NEW },
    ...fields,
  })
}

let wrapper: VueWrapper | null = null

function mountGate(detail: WorkItemDetail): VueWrapper {
  wrapper = mount(PlanGate, {
    props: { item: detail },
    attachTo: document.body,
    global: { components: { RouterLink: RouterLinkStub } },
  })
  return wrapper
}

/** A fake server that holds a concept and records what the gate posts. */
function server(onPost?: (request: Recorded) => Reply | undefined) {
  return stubFetch((request) => {
    if (request.method === 'GET' && request.url === '/api/v1/repositories/r1/concept') {
      return { body: { text: OLD, updated_at: '2026-12-01T00:00:00Z' } }
    }
    const override = onPost?.(request)
    if (override) return override
    return { body: { id: 'wi-1' } }
  })
}

const posts = (requests: Recorded[]): Recorded[] => requests.filter((r) => r.method === 'POST')

beforeEach(() => clearErrors())

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('PlanGate', () => {
  it('shows the summary, the round and every slice with its dependencies and criteria', async () => {
    server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    const text = gate.text()
    expect(text).toContain('Two slices.')
    expect(text).toContain('Round 1 of 3')
    expect(text).toContain('1. Slice a')
    expect(text).toContain('2. Slice b')
    expect(text).toContain('Depends on: a')
    expect(text).toContain('No dependencies')
    expect(text).toContain('About 300 changed lines')
    expect(text).toContain('a works')
    expect(text).toContain('Several slices: each becomes its own work item.')
    expect(gate.find('.markdown strong').text()).toBe('plan')
    expect(gate.find('[data-test="plan-concept"]').exists()).toBe(false)
  })

  it('shows what each own step of the refinement pipeline said above the plan, as plain text', async () => {
    server()
    const gate = mountGate(
      item(
        planInfo({
          checks: [
            { step_id: 'arch', state: 'done', blocking: true, verdict: 'approve', summary: 'Layers hold. <b>not bold</b>', findings: [], error: '', run_id: 'r1' },
            { step_id: 'sizes', state: 'done', blocking: false, verdict: 'approve', summary: 'Small.', findings: ['one is big'], error: '', run_id: 'r2' },
          ],
        }),
      ),
    )
    await flushPromises()

    const checks = gate.find('[data-test="plan-checks"]')
    expect(checks.exists()).toBe(true)
    expect(checks.text()).toContain('arch')
    expect(checks.text()).toContain('Layers hold. <b>not bold</b>')
    expect(checks.find('b').exists()).toBe(false)
    expect(checks.text()).toContain('one is big')
    expect(checks.text()).toContain('Findings send the plan back')
    expect(checks.text()).toContain('Notes only')
    expect(gate.find('[data-test="plan-check-open"]').exists()).toBe(false)
    // The checks stand above the plan text.
    const html = gate.html()
    expect(html.indexOf('data-test="plan-checks"')).toBeLessThan(html.indexOf('What changes and why'))
  })

  it('shows open findings clearly and a failed step as failed', async () => {
    server()
    const gate = mountGate(
      item(
        planInfo({
          checks: [
            { step_id: 'arch', state: 'done', blocking: true, verdict: 'rework', summary: 'Still wrong.', findings: ['layer crossed'], error: '', run_id: 'r1' },
            { step_id: 'sizes', state: 'failed', blocking: false, verdict: '', summary: '', findings: [], error: 'the session broke', run_id: 'r2' },
          ],
        }),
      ),
    )
    await flushPromises()

    expect(gate.find('[data-test="plan-check-arch"]').classes()).toContain('open')
    expect(gate.find('[data-test="plan-check-open"]').text()).toContain('Open findings')
    expect(gate.find('[data-test="plan-check-arch"]').text()).toContain('layer crossed')
    const failed = gate.find('[data-test="plan-check-failed"]')
    expect(failed.text()).toContain('This step failed')
    expect(failed.text()).toContain('the session broke')
  })

  it('shows no checks without own steps', async () => {
    server()
    const gate = mountGate(item(planInfo({ checks: [] })))
    await flushPromises()
    expect(gate.find('[data-test="plan-checks"]').exists()).toBe(false)
  })

  it('offers a select of the pipelines per slice with the description, and sends a changed choice as an edit', async () => {
    const { requests } = server()
    const pipelines = [
      { name: 'code', description: 'Use for code changes.', default: true },
      { name: 'docs', description: 'Use for documentation only.', default: false },
    ]
    const gate = mountGate(item(planInfo({ pipelines, slices: [slice('a', { pipeline: 'docs' }), slice('b')] })))
    await flushPromises()
    const selects = gate.findAll('[data-test="slice-pipeline"] select')
    expect(selects).toHaveLength(2)
    expect((selects[0]!.element as HTMLSelectElement).value).toBe('docs')
    expect((selects[1]!.element as HTMLSelectElement).value).toBe('code')
    expect(gate.findAll('[data-test="slice-pipeline-description"]').map((n) => n.text())).toEqual([
      'Use for documentation only.',
      'Use for code changes.',
    ])

    // Without a change nothing is sent as an edit.
    await gate.get('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1 })

    await selects[1]!.setValue('docs')
    await gate.get('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const body = posts(requests)[1]?.body as { plan?: { slices: Slice[] } }
    expect(body.plan?.slices.map((s) => s.pipeline)).toEqual(['docs', 'docs'])
  })

  it('shows no select when the state has at most one development pipeline', async () => {
    server()
    const gate = mountGate(item(planInfo({ pipelines: [{ name: 'code', description: 'd', default: true }] })))
    await flushPromises()
    expect(gate.find('[data-test="slice-pipeline"]').exists()).toBe(false)
  })

  it('lists the earlier work the plan saw with links, and nothing without it', async () => {
    server()
    const work = {
      id: 'wi-0',
      title: 'Passkey login for the API',
      summary: 'Passkeys sign users in.',
      repository_name: 'acme/api',
      pr_number: 12,
      pr_url: 'https://github.com/acme/api/pull/12',
    }
    const gate = mountGate(item(planInfo(), { earlier_work: [work] }))
    await flushPromises()
    const list = gate.find('[data-test="earlier-work"]')
    expect(list.text()).toContain('Earlier work the plan saw')
    expect(list.text()).toContain('acme/api #12')
    expect(list.text()).toContain('Passkeys sign users in.')
    expect(list.find('a').attributes('href')).toBe('https://github.com/acme/api/pull/12')
    expect(mountGate(item(planInfo())).find('[data-test="earlier-work"]').exists()).toBe(false)
  })

  it('shows the summary of a slice first and marks the rest as going to GitHub', async () => {
    server()
    const gate = mountGate(
      item(planInfo({ slices: [slice('a', { summary: 'Eine Ansicht bekommt einen roten Modus.' }), slice('b')] })),
    )
    await flushPromises()
    const articles = gate.findAll('article.slice')
    expect(articles[0]?.find('[data-test="slice-summary"]').text()).toBe('Eine Ansicht bekommt einen roten Modus.')
    expect(articles[0]?.find('[data-test="slice-github-note"]').text()).toContain('Goes to GitHub, in English')
    // The summary comes before the description in the page.
    const html = articles[0]?.html() ?? ''
    expect(html.indexOf('slice-summary')).toBeLessThan(html.indexOf('Build a.'))
    // An old plan without a summary renders as before.
    expect(articles[1]?.find('[data-test="slice-summary"]').exists()).toBe(false)
    expect(articles[1]?.find('[data-test="slice-github-note"]').exists()).toBe(false)
  })

  it('edits the summary, and leaves an empty one out of the plan', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ slices: [slice('a', { summary: 'Alt.' }), slice('b')] })))
    await flushPromises()
    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.find('#plan-summary-0').setValue('  Neu.  ')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices[0]?.summary).toBe('Neu.')
    expect('summary' in (body.plan.slices[1] ?? {})).toBe(false)
  })

  it('shows the skills of a slice and lets the owner remove one in the edit', async () => {
    const { requests } = server()
    const gate = mountGate(
      item(planInfo({ slices: [slice('a', { skills: ['repo:api', 'global:review'] }), slice('b')] })),
    )
    await flushPromises()
    const articles = gate.findAll('article.slice')
    expect(articles[0]?.find('[data-test="slice-skills"]').text()).toContain('repo:api')
    expect(articles[0]?.find('[data-test="slice-skills"]').text()).toContain('global:review')
    expect(articles[1]?.find('[data-test="slice-skills"]').exists()).toBe(false)

    await gate.find('[data-test="plan-edit"]').trigger('click')
    expect(gate.findAll('[data-test="plan-edit-skills"]')).toHaveLength(1)
    await gate.findAll('[data-test="plan-remove-skill"]')[0]?.trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices[0]?.skills).toEqual(['global:review'])
    expect('skills' in (body.plan.slices[1] ?? {})).toBe(false)
  })

  it('leaves the skills out of the plan when the owner removes the last one', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ slices: [slice('a', { skills: ['repo:api'] })] })))
    await flushPromises()
    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.find('[data-test="plan-remove-skill"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect('skills' in (body.plan.slices[0] ?? {})).toBe(false)
  })

  it('shows the references of a slice and lets the owner remove one before approval', async () => {
    const { requests } = server()
    const references = [
      { repository: 'acme/auth', why: 'built passkey login first' },
      { repository: 'acme/admin', why: 'same table' },
    ]
    const gate = mountGate(item(planInfo({ slices: [slice('a', { references }), slice('b')] })))
    await flushPromises()
    const articles = gate.findAll('article.slice')
    expect(articles[0]?.find('[data-test="slice-references"]').text()).toContain('acme/auth')
    expect(articles[0]?.find('[data-test="slice-references"]').text()).toContain('built passkey login first')
    expect(articles[1]?.find('[data-test="slice-references"]').exists()).toBe(false)

    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.findAll('[data-test="plan-remove-reference"]')[0]?.trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices[0]?.references).toEqual([{ repository: 'acme/admin', why: 'same table' }])
    expect('references' in (body.plan.slices[1] ?? {})).toBe(false)
  })

  it('says when one slice is implemented by the work item itself', async () => {
    server()
    const gate = mountGate(item(planInfo({ slices: [slice('only')] })))
    await flushPromises()
    expect(gate.text()).toContain('One slice: this work item implements it itself.')
  })

  it('explains the plan gate, and says why Approve is off while a proposal waits for a decision', async () => {
    server()
    const open = mountGate(item(planInfo()))
    await flushPromises()
    expect(open.find('[data-test="plan-intro"]').text()).toContain('plan gate')
    expect(open.find('[data-test="plan-approve-why"]').exists()).toBe(false)

    const waiting = mountGate(item(withConcept()))
    await flushPromises()
    const button = waiting.get('[data-test="plan-approve"]')
    expect(button.attributes('disabled')).toBeDefined()
    const why = waiting.get('[data-test="plan-approve-why"]')
    expect(button.attributes('aria-describedby')).toBe(why.attributes('id'))
  })

  it('approves the plan as proposed', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    expect(posts(requests)).toHaveLength(1)
    expect(posts(requests)[0]?.url).toBe('/api/v1/work-items/wi-1/plan/approve')
    expect(posts(requests)[0]?.body).toEqual({ round: 1 })
    expect(gate.emitted('changed')).toHaveLength(1)
  })

  it('edits a slice and approves with the edit', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-edit"]').trigger('click')
    expect(gate.find('[data-test="plan-approve"]').text()).toBe('Approve with edits')
    await gate.find('#plan-title-0').setValue('Renamed slice')
    await gate.find('#plan-acceptance-0').setValue('first\n\n second \n')
    await gate.find('#plan-planned-1').setValue('web/src/\ninternal/b')
    await gate.find('#plan-lines-1').setValue('450')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { round: number; plan: { plan: string; slices: Slice[] } }
    expect(body.round).toBe(1)
    expect(body.plan.plan).toBe('The **plan** text.')
    expect(body.plan.slices).toEqual([
      slice('a', { title: 'Renamed slice', acceptance: ['first', 'second'] }),
      slice('b', { depends_on: ['a'], planned_paths: ['web/src/', 'internal/b'], estimated_lines: 450 }),
    ])
  })

  it('shows the branch of each slice and edits its type and name', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    expect(gate.findAll('[data-test="slice-branch"]').map((el) => el.text())).toEqual(['feat/work-a', 'feat/work-b'])

    await gate.find('[data-test="plan-edit"]').trigger('click')
    expect(gate.findAll('#plan-type-0 option').map((el) => el.text())).toEqual([
      'feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style',
    ])
    await gate.find('#plan-type-1').setValue('fix')
    await gate.find('#plan-branch-1').setValue('  the-cache-bug ')
    expect(gate.text()).toContain('The branch is fix/the-cache-bug.')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices.map((s) => [s.type, s.branch])).toEqual([
      ['feat', 'work-a'],
      ['fix', 'the-cache-bug'],
    ])
  })

  it('removes a slice together with the dependencies on it, and adds one', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.findAll('[data-test="plan-remove-slice"]')[0]?.trigger('click')
    await gate.find('[data-test="plan-add-slice"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices.map((s) => s.key)).toEqual(['b', 'slice-2'])
    expect(body.plan.slices[0]?.depends_on).toEqual([])
  })

  it('sets a dependency with the checkboxes', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-edit"]').trigger('click')
    // The checkbox of slice a for b is off, and slice b depends on a. Turn it off.
    const checkboxes = gate.findAll('input[type="checkbox"]')
    expect(checkboxes).toHaveLength(2)
    expect((checkboxes[1]?.element as HTMLInputElement).checked).toBe(true)
    await checkboxes[1]?.setValue(false)
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { plan: { slices: Slice[] } }
    expect(body.plan.slices[1]?.depends_on).toEqual([])
  })

  it('discards the edits', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.find('#plan-title-0').setValue('Renamed slice')
    await gate.find('[data-test="plan-cancel-edit"]').trigger('click')
    expect(gate.text()).toContain('1. Slice a')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1 })
  })

  it('sends the plan back with a comment', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    expect(gate.find('#plan-comment').exists()).toBe(false)
    await gate.find('[data-test="plan-send-back"]').trigger('click')
    expect(gate.find('[data-test="plan-send"]').attributes('disabled')).toBeDefined()
    await gate.find('#plan-comment').setValue('  Use one slice.  ')
    await gate.find('form').trigger('submit')
    await flushPromises()

    expect(posts(requests)).toHaveLength(1)
    expect(posts(requests)[0]?.url).toBe('/api/v1/work-items/wi-1/plan/reject')
    expect(posts(requests)[0]?.body).toEqual({ round: 1, comment: 'Use one slice.' })
    expect(gate.emitted('changed')).toHaveLength(1)
  })

  it('does not offer to send the plan back at the round limit, but still approves', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ round: 3 }), { plan_rounds: 3 }))
    await flushPromises()

    expect(gate.find('[data-test="plan-send-back"]').attributes('disabled')).toBeDefined()
    expect(gate.find('[data-test="plan-limit"]').text()).toBe(
      'The limit of 3 plan rounds is reached. Approve, edit or cancel the work item.',
    )
    expect(gate.find('[data-test="plan-edit"]').attributes('disabled')).toBeUndefined()
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 3 })
  })

  it('shows the error of the server and reloads', async () => {
    server((request) =>
      request.method === 'POST' ? { status: 409, body: { error: 'the plan is at round 2, not round 1, reload the page' } } : undefined,
    )
    const gate = mountGate(item(planInfo()))
    await flushPromises()

    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    expect(errors.map((notice) => notice.message)).toEqual(['the plan is at round 2, not round 1, reload the page'])
    expect(gate.emitted('changed')).toHaveLength(1)
  })

  it('offers no decision when the gate is closed', async () => {
    server()
    const gate = mountGate(item(planInfo({ state: 'approved', edited: true }), { card_reason: '', phase: 'waiting_children' }))
    await flushPromises()

    expect(gate.find('[data-test="plan-approve"]').exists()).toBe(false)
    expect(gate.find('[data-test="plan-send-back"]').exists()).toBe(false)
    expect(gate.text()).toContain('Approved')
    expect(gate.text()).toContain('Edited by you')
  })

  it('shows the comment of a plan that was sent back', async () => {
    server()
    const gate = mountGate(item(planInfo({ state: 'rejected', comment: 'Use one slice.' }), { card_reason: '', phase: 'ready' }))
    await flushPromises()
    expect(gate.text()).toContain('Sent back')
    expect(gate.text()).toContain('Use one slice.')
  })
})

describe('PlanGate, concept change', () => {
  it('shows the reason and a diff with added and removed lines marked in text', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    expect(requests.some((r) => r.method === 'GET' && r.url === '/api/v1/repositories/r1/concept')).toBe(true)
    const section = gate.find('[data-test="plan-concept"]')
    expect(section.text()).toContain('The idea adds goal three and four.')
    const rows = gate.findAll('[data-test="plan-concept-diff"] li').map((li) => li.text())
    // Each row starts with its mark, then the text for a screen reader, then the line.
    expect(rows).toContain('+Added line: Goal three.')
    expect(rows).toContain('+Added line: Goal four.')
    expect(rows).toContain('-Removed line: Goal two.')
    expect(section.text()).toContain('3 added, 1 removed')
    // The marks are text, so the colour is not the only sign.
    expect(gate.find('.diff .added .mark').text()).toBe('+')
    expect(gate.find('.diff .removed .mark').text()).toBe('-')
  })

  it('folds a long unchanged stretch', async () => {
    const long = Array.from({ length: 30 }, (_, i) => `line ${i}`).join('\n') + '\n'
    stubFetch((request) =>
      request.method === 'GET' ? { body: { text: long, updated_at: null } } : { body: {} },
    )
    const gate = mountGate(item(withConcept({ concept_change: { reason: 'r', text: long + 'extra\n' } })))
    await flushPromises()
    // Three lines of context stay before the added line, the other 27 are folded.
    expect(gate.find('.diff .gap').text()).toBe('27 unchanged lines')
  })

  it('needs a decision on the concept before the plan can be approved', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    expect(gate.find('[data-test="plan-approve"]').attributes('disabled')).toBeDefined()
    expect(gate.text()).toContain('Decide on the concept change first.')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    expect(posts(requests)).toHaveLength(0)
  })

  it('accepts the concept change with the approval', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    await gate.find('[data-test="concept-accept"]').trigger('click')
    expect(gate.find('[data-test="concept-accept"]').attributes('aria-pressed')).toBe('true')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    expect(posts(requests)[0]?.body).toEqual({ round: 1, concept: 'accept' })
  })

  it('edits the concept before it accepts, and the diff follows the edit', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    await gate.find('[data-test="concept-edit"]').trigger('click')
    const field = gate.find('#plan-concept-text')
    expect((field.element as HTMLTextAreaElement).value).toBe(NEW)
    await field.setValue('# Concept\n\nGoal one.\n\nMy own goal.\n')
    const rows = gate.findAll('[data-test="plan-concept-diff"] li').map((li) => li.text())
    expect(rows).toContain('+Added line: My own goal.')
    expect(rows).not.toContain('+Added line: Goal four.')

    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({
      round: 1,
      concept: 'accept',
      concept_text: '# Concept\n\nGoal one.\n\nMy own goal.\n',
    })
  })

  it('rejects the concept change and still approves the slices', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    await gate.find('[data-test="concept-reject"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, concept: 'reject' })
  })

  it('decides on the concept and on an edited plan together', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept()))
    await flushPromises()

    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.find('#plan-title-0').setValue('Renamed')
    await gate.find('[data-test="concept-accept"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { concept: string; plan: { slices: Slice[] } }
    expect(body.concept).toBe('accept')
    expect(body.plan.slices[0]?.title).toBe('Renamed')
    expect(body.plan).not.toHaveProperty('concept_change')
  })

  it('warns when the concept changed meanwhile and allows only a rejection', async () => {
    const { requests } = server()
    const gate = mountGate(item(withConcept({ concept_stale: true })))
    await flushPromises()

    expect(gate.find('[data-test="plan-concept-stale"]').text()).toContain('docs/concept.md changed in the repository after the plan session read it')
    expect(gate.find('[data-test="concept-accept"]').attributes('disabled')).toBeDefined()
    expect(gate.find('[data-test="concept-edit"]').attributes('disabled')).toBeDefined()
    expect(gate.find('[data-test="concept-reject"]').attributes('disabled')).toBeUndefined()
    // The plan can still be sent back, which discards the change.
    expect(gate.find('[data-test="plan-send-back"]').attributes('disabled')).toBeUndefined()

    await gate.find('[data-test="concept-reject"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, concept: 'reject' })
  })

  it('tells the owner what became of the change after the decision', async () => {
    server()
    const accepted = mountGate(item(withConcept({ state: 'approved', concept_state: 'accepted' }), { card_reason: '' }))
    await flushPromises()
    expect(accepted.text()).toContain('The concept change was accepted.')
    expect(accepted.find('[data-test="concept-accept"]').exists()).toBe(false)
    accepted.unmount()

    wrapper = null
    const rejected = mountGate(item(withConcept({ state: 'rejected', concept_state: 'rejected' }), { card_reason: '' }))
    await flushPromises()
    expect(rejected.text()).toContain('The concept change was rejected.')
  })
})

const ADR_ONE = { title: 'Use a queue', context: 'Load is bursty.', decision: 'Put a queue in front.', consequences: 'One more service.' }
const ADR_TWO = { title: 'Keep the schema', context: '', decision: 'No schema change.', consequences: '' }

function withAdrs(fields: Partial<PlanInfo> = {}): PlanInfo {
  return planInfo({
    adrs: [ADR_ONE, ADR_TWO],
    adr_states: [{ state: 'proposed' }, { state: 'proposed' }],
    ...fields,
  })
}

describe('PlanGate, ADR proposals', () => {
  it('shows each proposal apart from the slices', async () => {
    server()
    const gate = mountGate(item(withAdrs()))
    await flushPromises()
    const cards = gate.findAll('[data-test="plan-adr"]')
    expect(cards).toHaveLength(2)
    expect(cards[0]?.text()).toContain('Use a queue')
    expect(cards[0]?.text()).toContain('Put a queue in front.')
    expect(cards[1]?.text()).not.toContain('Context')
  })

  it('shows no section for a plan without proposals', async () => {
    server()
    const gate = mountGate(item(planInfo()))
    await flushPromises()
    expect(gate.find('[data-test="plan-adrs"]').exists()).toBe(false)
  })

  it('needs a decision on every proposal before the plan can be approved', async () => {
    const { requests } = server()
    const gate = mountGate(item(withAdrs()))
    await flushPromises()
    expect(gate.find('[data-test="plan-approve"]').attributes('disabled')).toBeDefined()

    await gate.findAll('[data-test="adr-accept"]')[0]?.trigger('click')
    expect(gate.find('[data-test="plan-approve"]').attributes('disabled')).toBeDefined()
    await gate.findAll('[data-test="adr-reject"]')[1]?.trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    expect(posts(requests)[0]?.body).toEqual({
      round: 1,
      adrs: [{ decision: 'accept' }, { decision: 'reject' }],
    })
  })

  it('sends the text the owner edited with an accepted proposal', async () => {
    const { requests } = server()
    const gate = mountGate(item(withAdrs()))
    await flushPromises()
    await gate.findAll('[data-test="adr-edit"]')[0]?.trigger('click')
    await gate.find('#adr-0-decision').setValue('  Put a durable queue in front.  ')
    await gate.findAll('[data-test="adr-reject"]')[1]?.trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()

    const body = posts(requests)[0]?.body as { adrs: { decision: string; proposal?: Record<string, string> }[] }
    expect(body.adrs[0]).toEqual({
      decision: 'accept',
      proposal: { ...ADR_ONE, decision: 'Put a durable queue in front.', slice: 'a' },
    })
    expect(body.adrs[1]).toEqual({ decision: 'reject' })
  })

  it('offers the slices of the plan and sends the slice that the owner picks', async () => {
    const { requests } = server()
    const gate = mountGate(item(withAdrs({ adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    const select = gate.find<HTMLSelectElement>('[data-test="adr-slice"]')
    expect(select.findAll('option').map((option) => option.text())).toEqual(['a', 'b'])
    expect(select.element.value).toBe('a')
    await gate.find('[data-test="adr-accept"]').trigger('click')
    await select.setValue('b')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    // The text stays as it was. Only the slice travels with it.
    expect(posts(requests)[0]?.body).toEqual({ round: 1, adrs: [{ decision: 'accept', proposal: { ...ADR_ONE, slice: 'b' } }] })
  })

  it('starts at the slice that the plan names for a proposal', async () => {
    const { requests } = server()
    const gate = mountGate(item(withAdrs({ adrs: [{ ...ADR_ONE, slice: 'b' }], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    expect(gate.find<HTMLSelectElement>('[data-test="adr-slice"]').element.value).toBe('b')
    await gate.find('[data-test="adr-accept"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, adrs: [{ decision: 'accept' }] })
  })

  it('offers no slice and says where the file goes when the settings keep records out of the repository', async () => {
    server()
    const gate = mountGate(item(withAdrs({ adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }], records_in_config: true })))
    await flushPromises()
    expect(gate.find('[data-test="plan-adrs-in-config"]').exists()).toBe(true)
    expect(gate.find('[data-test="adr-slice"]').exists()).toBe(false)
    const plain = mountGate(item(withAdrs({ adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    expect(plain.find('[data-test="plan-adrs-in-config"]').exists()).toBe(false)
  })

  it('offers no slice for a plan with one slice and none for a rejected proposal', async () => {
    server()
    const one = mountGate(item(planInfo({ slices: [slice('a')], adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    expect(one.find('[data-test="adr-slice"]').exists()).toBe(false)
    one.unmount()
    const gate = mountGate(item(withAdrs({ adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    await gate.find('[data-test="adr-reject"]').trigger('click')
    expect(gate.find('[data-test="adr-slice"]').exists()).toBe(false)
  })

  it('blocks an edited proposal without a decision text', async () => {
    server()
    const gate = mountGate(item(withAdrs({ adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] })))
    await flushPromises()
    await gate.find('[data-test="adr-edit"]').trigger('click')
    await gate.find('#adr-0-decision').setValue('')
    expect(gate.find('[data-test="plan-approve"]').attributes('disabled')).toBeDefined()
  })

  it('tells the owner what became of each proposal', async () => {
    server()
    const gate = mountGate(
      item(withAdrs({ state: 'approved', adr_states: [{ state: 'accepted' }, { state: 'rejected' }] }), { card_reason: '' }),
    )
    await flushPromises()
    const cards = gate.findAll('[data-test="plan-adr"]')
    expect(cards[0]?.text()).toContain('Accepted')
    expect(cards[1]?.text()).toContain('Rejected')
    expect(cards[0]?.find('[data-test="adr-accept"]').exists()).toBe(false)
    expect(cards[0]?.find('[data-test="adr-slice"]').exists()).toBe(false)
  })

  it('keeps the decision records of a slice when the owner edits the slices', async () => {
    const { requests } = server()
    const withNames = planInfo({ slices: [slice('a', { decisions: ['ADR-0003', 'global ADR-0001'] })] })
    const gate = mountGate(item(withNames))
    await flushPromises()
    await gate.find('[data-test="plan-edit"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    const plan = posts(requests)[0]?.body as { plan: { slices: { decisions?: string[] }[] } }
    expect(plan.plan.slices[0]?.decisions).toEqual(['ADR-0003', 'global ADR-0001'])
  })
})

const SKILL = {
  name: 'passkey-login',
  description: 'Add passkey login.',
  text: '---\nname: passkey-login\ndescription: Add passkey login.\n---\n\nSteps.\n',
}

describe('PlanGate, global proposals', () => {
  it('shows a global record apart from the records of the repository and marks it', async () => {
    server()
    const gate = mountGate(item(withAdrs({ adrs: [ADR_ONE, { ...ADR_TWO, global: true }] })))
    await flushPromises()
    expect(gate.find('[data-test="plan-adrs"]').findAll('[data-test="plan-adr"]')).toHaveLength(1)
    const global = gate.find('[data-test="plan-adrs-global"]')
    expect(global.findAll('[data-test="plan-adr"]')).toHaveLength(1)
    expect(global.find('[data-test="global-badge"]').exists()).toBe(true)
    expect(global.find('[data-test="plan-global-hint"]').text()).toContain('activate the new state')
    // A global record names no slice.
    expect(global.find('[data-test="adr-slice"]').exists()).toBe(false)
  })

  it('keeps the order of the decisions when a global record comes first', async () => {
    const { requests } = server()
    const gate = mountGate(item(withAdrs({ adrs: [{ ...ADR_TWO, global: true }, ADR_ONE] })))
    await flushPromises()
    await gate.find('[data-test="plan-adrs-global"] [data-test="adr-accept"]').trigger('click')
    await gate.find('[data-test="plan-adrs"] [data-test="adr-reject"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, adrs: [{ decision: 'accept' }, { decision: 'reject' }] })
  })

  it('shows a skill with its text and needs a decision on it', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ global_skills: [SKILL], skill_states: [{ state: 'proposed' }] })))
    await flushPromises()
    expect(gate.find('[data-test="skill-text"]').text()).toContain('Steps.')
    expect(gate.find('[data-test="plan-skills-hint"]').text()).toContain('activate the new state')
    expect(gate.find('[data-test="plan-approve"]').attributes('disabled')).toBeDefined()
    await gate.find('[data-test="skill-accept"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, skills: [{ decision: 'accept' }] })
  })

  it('sends the edited text of a skill and no description', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ global_skills: [SKILL], skill_states: [{ state: 'proposed' }] })))
    await flushPromises()
    await gate.find('[data-test="skill-edit"]').trigger('click')
    await gate.find('#skill-0-text').setValue('---\nname: passkey-login\ndescription: Other.\n---\n\nMore.\n')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({
      round: 1,
      skills: [{ decision: 'accept', proposal: { name: 'passkey-login', description: '', text: '---\nname: passkey-login\ndescription: Other.\n---\n\nMore.\n' } }],
    })
  })

  it('keeps the choices of the owner when a poll brings the same plan again', async () => {
    server()
    const make = (): WorkItemDetail =>
      item(planInfo({ global_skills: [SKILL], skill_states: [{ state: 'proposed' }], adrs: [ADR_ONE], adr_states: [{ state: 'proposed' }] }))
    const gate = mountGate(make())
    await flushPromises()
    await gate.find('[data-test="skill-reject"]').trigger('click')
    await gate.find('[data-test="adr-accept"]').trigger('click')
    await gate.setProps({ item: make() })
    await flushPromises()
    expect(gate.find('[data-test="skill-reject"]').attributes('aria-pressed')).toBe('true')
    expect(gate.find('[data-test="adr-accept"]').attributes('aria-pressed')).toBe('true')
  })

  it('sends a reject for a skill', async () => {
    const { requests } = server()
    const gate = mountGate(item(planInfo({ global_skills: [SKILL], skill_states: [{ state: 'proposed' }] })))
    await flushPromises()
    await gate.find('[data-test="skill-reject"]').trigger('click')
    await gate.find('[data-test="plan-approve"]').trigger('click')
    await flushPromises()
    expect(posts(requests)[0]?.body).toEqual({ round: 1, skills: [{ decision: 'reject' }] })
  })
})
