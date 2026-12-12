import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { LearningInfo, WorkItemDetail } from '../api/types'
import { clearErrors } from '../state'
import { stubFetch } from '../test/fetch'
import LearningsPanel from './LearningsPanel.vue'

const usage = {
  input_tokens: 0,
  output_tokens: 0,
  cache_read_tokens: 0,
  cache_creation_tokens: 0,
  estimated_cost_usd: 0,
  wall_seconds: 0,
  cost_kind: 'unknown' as const,
}

const RECORD = {
  title: 'Passkeys come first',
  context: 'Two apps researched it.',
  decision: 'Offer passkeys first.',
  consequences: 'A recovery path is needed.',
  global: true,
}
const SKILL = {
  name: 'passkey-login',
  description: 'Add passkey login.',
  text: '---\nname: passkey-login\ndescription: Add passkey login.\n---\n\nSteps.\n',
}

function learning(fields: Partial<LearningInfo> = {}): LearningInfo {
  return {
    state: 'proposed',
    reason: '',
    summary: 'One how-to emerged.',
    adrs: [RECORD],
    adr_states: [{ state: 'proposed' }],
    global_skills: [SKILL],
    skill_states: [{ state: 'proposed' }],
    created_at: '2026-12-08T08:00:00Z',
    updated_at: '2026-12-08T08:05:00Z',
    decided_at: null,
    ...fields,
  }
}

function item(info: LearningInfo | null): WorkItemDetail {
  return {
    id: 'wi-1',
    repository_id: 'r1',
    repository_name: 'acme/app',
    title: 'Passkey login',
    priority: 1,
    phase: 'done',
    next_step: 'merge',
    rework_rounds: 0,
    attempts: 0,
    paused: false,
    head_sha: '',
    branch: '',
    commit_type: '',
    branch_slug: '',
    pr_number: 7,
    pr_url: '',
    card_reason: '',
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
    body: '',
    planned_paths: [],
    generated_paths: [],
    skills: [],
    feedback: '',
    limits: { max_changed_lines: 5000, max_context_tokens: 150000, max_rework_rounds: 5, max_attempts: 3, max_ci_reruns: 1, max_plan_rounds: 3 },
    runs: [],
    cards: [],
    audit: [],
    plan: null,
    children: [],
    parent: null,
    depends_on: [],
    learning: info,
  }
}

let wrapper: VueWrapper | null = null

function mountPanel(detail: WorkItemDetail): VueWrapper {
  wrapper = mount(LearningsPanel, { props: { item: detail }, attachTo: document.body })
  return wrapper
}

beforeEach(() => clearErrors())

afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  vi.unstubAllGlobals()
})

describe('LearningsPanel', () => {
  it('shows nothing for a work item without a learnings step', () => {
    expect(mountPanel(item(null)).find('[data-test="learnings"]').exists()).toBe(false)
  })

  it.each([
    ['skipped', 'Skipped'],
    ['pending', 'Queued'],
    ['running', 'Running'],
    ['nothing', 'Nothing found'],
    ['proposed', 'Proposals open'],
    ['done', 'Done'],
    ['failed', 'Failed'],
  ] as const)('names the state %s', (state, text) => {
    const panel = mountPanel(item(learning({ state, adrs: [], adr_states: [], global_skills: [], skill_states: [] })))
    expect(panel.find('[data-test="learnings-state"]').text()).toBe(text)
  })

  it('says why a step was skipped and that a failure is not tried again', () => {
    let panel = mountPanel(item(learning({ state: 'skipped', reason: 'switch_off', adrs: [], global_skills: [] })))
    expect(panel.find('[data-test="learnings-skip"]').text()).toContain('switch')
    panel.unmount()
    panel = mountPanel(item(learning({ state: 'failed', reason: 'over_wall_time', adrs: [], global_skills: [] })))
    expect(panel.find('[data-test="learnings-failed"]').text()).toContain('not tried again')
    expect(panel.text()).toContain('over_wall_time')
  })

  it('needs a decision on every proposal before it saves', async () => {
    const { requests } = stubFetch(() => ({ body: { id: 'wi-1' } }))
    const panel = mountPanel(item(learning()))
    expect(panel.find('[data-test="learnings-decide"]').attributes('disabled')).toBeDefined()
    await panel.find('[data-test="adr-accept"]').trigger('click')
    expect(panel.find('[data-test="learnings-decide"]').attributes('disabled')).toBeDefined()
    await panel.find('[data-test="skill-reject"]').trigger('click')
    await panel.find('[data-test="learnings-decide"]').trigger('click')
    await flushPromises()
    const post = requests.find((r) => r.method === 'POST')
    expect(post?.url).toBe('/api/v1/work-items/wi-1/learnings/decide')
    expect(post?.body).toEqual({ adrs: [{ decision: 'accept' }], skills: [{ decision: 'reject' }] })
    expect(panel.emitted('changed')).toHaveLength(1)
  })

  it('sends an edited record as a global one and an edited skill as its text only', async () => {
    const { requests } = stubFetch(() => ({ body: { id: 'wi-1' } }))
    const panel = mountPanel(item(learning()))
    await panel.find('[data-test="adr-edit"]').trigger('click')
    await panel.find('#learning-adr-0-title').setValue('Passkeys before passwords')
    await panel.find('[data-test="skill-edit"]').trigger('click')
    await panel.find('#learning-skill-0-text').setValue('---\nname: passkey-login\ndescription: Other.\n---\n\nMore.\n')
    await panel.find('[data-test="learnings-decide"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
      adrs: [
        {
          decision: 'accept',
          proposal: {
            title: 'Passkeys before passwords',
            context: 'Two apps researched it.',
            decision: 'Offer passkeys first.',
            consequences: 'A recovery path is needed.',
            global: true,
          },
        },
      ],
      skills: [{ decision: 'accept', proposal: { name: 'passkey-login', description: '', text: '---\nname: passkey-login\ndescription: Other.\n---\n\nMore.\n' } }],
    })
  })

  it('blocks an edit with an empty title', async () => {
    stubFetch(() => ({ body: {} }))
    const panel = mountPanel(item(learning({ global_skills: [], skill_states: [] })))
    await panel.find('[data-test="adr-edit"]').trigger('click')
    await panel.find('#learning-adr-0-title').setValue('')
    expect(panel.find('[data-test="learnings-decide"]').attributes('disabled')).toBeDefined()
  })

  describe('a refresh of the page data', () => {
    it('keeps a typed edit and a choice when the same record comes again', async () => {
      const panel = mountPanel(item(learning()))
      await panel.find('[data-test="adr-edit"]').trigger('click')
      await panel.find('#learning-adr-0-title').setValue('Passkeys before passwords')
      await panel.find('[data-test="skill-reject"]').trigger('click')

      // A poll brings new objects with the same content.
      await panel.setProps({ item: item(learning({ updated_at: '2026-12-08T08:06:00Z' })) })

      expect((panel.find('#learning-adr-0-title').element as HTMLInputElement).value).toBe('Passkeys before passwords')
      expect(panel.find('[data-test="skill-reject"]').attributes('aria-pressed')).toBe('true')
      expect(panel.find('[data-test="learnings-decide"]').attributes('disabled')).toBeUndefined()
    })

    it('resets the edit and the choice when a record changed', async () => {
      const panel = mountPanel(item(learning()))
      await panel.find('[data-test="adr-edit"]').trigger('click')
      await panel.find('#learning-adr-0-title').setValue('Passkeys before passwords')
      await panel.find('[data-test="skill-reject"]').trigger('click')

      await panel.setProps({ item: item(learning({ adrs: [{ ...RECORD, decision: 'Offer passwords first.' }] })) })

      expect(panel.find('#learning-adr-0-title').exists()).toBe(false)
      expect(panel.find('[data-test="skill-reject"]').attributes('aria-pressed')).toBe('false')
      expect(panel.find('[data-test="learnings-decide"]').attributes('disabled')).toBeDefined()
    })

    it('resets the choices when the number of proposals changes', async () => {
      const panel = mountPanel(item(learning()))
      await panel.find('[data-test="skill-reject"]').trigger('click')
      await panel.setProps({ item: item(learning({ global_skills: [SKILL, { ...SKILL, name: 'other' }], skill_states: [{ state: 'proposed' }, { state: 'proposed' }] })) })
      expect(panel.findAll('[data-test="skill-reject"]').every((button) => button.attributes('aria-pressed') === 'false')).toBe(true)
    })
  })

  it('shows the decided proposals without a choice', () => {
    const panel = mountPanel(
      item(learning({ state: 'done', adr_states: [{ state: 'accepted' }], skill_states: [{ state: 'rejected' }], decided_at: '2026-12-08T09:00:00Z' })),
    )
    expect(panel.find('[data-test="adr-accept"]').exists()).toBe(false)
    expect(panel.find('[data-test="learnings-decide"]').exists()).toBe(false)
    expect(panel.find('[data-test="learnings-adrs"]').text()).toContain('Accepted')
    expect(panel.find('[data-test="learnings-skills"]').text()).toContain('Rejected')
  })
})
