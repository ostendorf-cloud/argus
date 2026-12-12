import { mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it } from 'vitest'
import type { Run } from '../api/types'
import { setLocale } from '../i18n'
import type { PipelineInput } from '../lib/pipeline'
import PipelineLine from './PipelineLine.vue'

const base: PipelineInput = {
  phase: 'running',
  next_step: 'review',
  card_reason: '',
  rework_rounds: 2,
  plan_rounds: 0,
  parent_id: '',
  children_total: 0,
  children_done: 0,
}

function run(step: string): Run {
  return {
    id: `r-${step}`,
    work_item_id: 'wi1',
    step,
    device_id: 'd',
    device_name: 'd',
    session_id: 's',
    model: '',
    effort: '',
    model_used: '',
    config_commit: '',
    status: 'succeeded',
    started_at: '2026-12-01T00:00:00Z',
    finished_at: null,
    usage: {
      input_tokens: 1000,
      output_tokens: 500,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      estimated_cost_usd: 1.25,
      wall_seconds: 1,
      cost_kind: 'reported',
    },
    context_tokens: 0,
    result: {},
    error: '',
  }
}

beforeEach(() => setLocale('en'))

describe('PipelineLine', () => {
  it('writes the state of every station as text', () => {
    const view = mount(PipelineLine, { props: { item: base } })
    const stations = view.findAll('li')
    expect(stations.map((li) => li.attributes('data-state'))).toEqual(['done', 'done', 'current', 'pending'])
    expect(stations[0]?.text()).toContain('Implement')
    expect(stations[0]?.text()).toContain('Done')
    expect(stations[1]?.text()).toContain('Checks')
    expect(stations[2]?.text()).toContain('In progress')
    expect(stations[3]?.text()).toContain('Not reached')
  })

  it('shows rework rounds, runs, tokens and cost', () => {
    const view = mount(PipelineLine, { props: { item: base, runs: [run('implement'), run('rework'), run('review')] } })
    const implement = view.get('[data-station="implement"]')
    const review = view.get('[data-station="review"]')
    expect(implement.text()).toContain('2 runs, 3K tokens')
    expect(implement.text()).toContain('$2.50')
    expect(implement.text()).toContain('Rework rounds: 2')
    expect(review.text()).toContain('1 run, 1.5K tokens')
  })

  it('says that the merge waits for CI', () => {
    const view = mount(PipelineLine, { props: { item: { ...base, phase: 'waiting_ci', next_step: 'merge' } } })
    expect(view.get('[data-station="merge"]').text()).toContain('Waiting for CI')
    expect(view.get('[data-station="merge"]').attributes('data-state')).toBe('current')
  })

  it('names a stop and a wait in words', () => {
    const waiting = mount(PipelineLine, { props: { item: { ...base, phase: 'waiting_owner', card_reason: 'question' } } })
    expect(waiting.get('[data-station="review"]').text()).toContain('Waiting for you')
    const stopped = mount(PipelineLine, { props: { item: { ...base, phase: 'waiting_owner', card_reason: 'budget' } } })
    expect(stopped.get('[data-station="review"]').text()).toContain('Stopped')
  })

  it('shows the merged slices of a parent instead of the last four stations', () => {
    const view = mount(PipelineLine, {
      props: { item: { ...base, phase: 'waiting_children', next_step: 'plan', plan_rounds: 1, children_total: 3, children_done: 1 } },
    })
    expect(view.findAll('li').map((li) => li.attributes('data-station'))).toEqual(['plan', 'approval', 'slices'])
    expect(view.get('[data-station="slices"]').text()).toContain('1 of 3 slices merged')
  })

  it('draws a compact line without texts and labels it for screen readers', () => {
    const view = mount(PipelineLine, { props: { item: base, compact: true } })
    const line = view.get('[data-test="pipeline-compact"]')
    expect(line.findAll('li')).toHaveLength(4)
    expect(line.text()).toBe('')
    expect(line.attributes('role')).toBe('img')
    expect(line.attributes('aria-label')).toContain('Implement: Done (Rework rounds: 2)')
    expect(line.attributes('aria-label')).toContain('Review: In progress')
    expect(line.findAll('li').map((li) => li.classes()[0])).toEqual(['done', 'done', 'current', 'pending'])
  })

  it('shows the own steps of the pipeline in order with their state, notes and findings as plain text', () => {
    const steps = [
      { id: 'write', kind: 'implement' },
      { id: 'style', kind: 'session', brief: 'b', access: 'write', result: 'notes' },
      { id: 'checks', kind: 'precheck' },
      { id: 'review', kind: 'review' },
      { id: 'secrets', kind: 'session', brief: 'b', access: 'read', result: 'blocking' },
      { id: 'ship', kind: 'merge' },
    ]
    const own = (id: string, step: string, result: Run['result']): Run => ({
      ...run(step),
      id: `r-${id}`,
      step_id: id,
      result,
    })
    const view = mount(PipelineLine, {
      props: {
        item: { ...base, next_step: 'session_read', stage: 'secrets' },
        steps,
        runs: [
          own('style', 'session_write', { summary: 'Fixed <b>two</b> sentences.' }),
          own('secrets', 'session_read', { summary: 'One token.', verdict: 'rework', findings: ['a token in the docs'] }),
        ],
      },
    })
    expect(view.findAll('li').map((li) => li.attributes('data-station'))).toEqual([
      'implement',
      'own:style',
      'checks',
      'review',
      'own:secrets',
      'merge',
    ])
    expect(view.findAll('li').map((li) => li.attributes('data-state'))).toEqual([
      'done',
      'done',
      'done',
      'done',
      'current',
      'pending',
    ])
    const style = view.get('[data-station="own:style"]')
    expect(style.text()).toContain('style')
    expect(style.text()).toContain('Own step')
    // The text of a step is plain text, never markup.
    expect(style.get('[data-test="own-report"]').text()).toBe('Fixed <b>two</b> sentences.')
    expect(style.find('b').exists()).toBe(false)
    const secrets = view.get('[data-station="own:secrets"]')
    expect(secrets.findAll('[data-test="own-report"]').map((n) => n.text())).toEqual(['One token.', '- a token in the docs'])
  })

  it('shows a failed check of the refinement pipeline as failed and says the plan gate opened anyway', () => {
    const checks = [
      { id: 'arch', kind: 'session', access: 'read', result: 'blocking' },
      { id: 'sizes', kind: 'session', access: 'read', result: 'notes' },
    ]
    const item = { ...base, phase: 'waiting_owner', next_step: 'plan', card_reason: 'plan_gate', plan_rounds: 1, plan: { state: 'proposed' } }
    const view = mount(PipelineLine, {
      props: {
        item,
        checks,
        runs: [
          run('plan'),
          { ...run('session_read'), step_id: 'refine:arch', result: { summary: 'Fine.', verdict: 'approve' } },
          { ...run('session_read'), id: 'r-sizes', step_id: 'refine:sizes', status: 'failed' },
        ],
      },
    })
    const failed = view.get('[data-station="check:sizes"]')
    expect(failed.attributes('data-state')).toBe('failed')
    expect(failed.text()).toContain('Failed')
    expect(failed.text()).not.toContain('Stopped')
    expect(failed.text()).toContain('The plan gate opened anyway.')
    // A check that passed has neither the word nor the hint.
    const passed = view.get('[data-station="check:arch"]')
    expect(passed.text()).not.toContain('plan gate opened')
    // A real stop keeps its word.
    const cancelled = mount(PipelineLine, { props: { item: { ...base, phase: 'cancelled' } } })
    expect(cancelled.text()).toContain('Stopped')
  })

  it('follows the language', () => {
    setLocale('de')
    const view = mount(PipelineLine, { props: { item: base } })
    expect(view.get('[data-station="implement"]').text()).toContain('Umsetzen')
    expect(view.get('[data-station="implement"]').text()).toContain('Erledigt')
  })
})
