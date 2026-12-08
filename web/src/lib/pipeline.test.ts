import { describe, expect, it } from 'vitest'
import type { Run } from '../api/types'
import { pipeline, type PipelineInput, type StationKey, type StationState } from './pipeline'

function input(fields: Partial<PipelineInput> = {}): PipelineInput {
  return {
    phase: 'running',
    next_step: 'implement',
    card_reason: '',
    rework_rounds: 0,
    plan_rounds: 0,
    parent_id: '',
    children_total: 0,
    children_done: 0,
    ...fields,
  }
}

function states(item: PipelineInput, runs?: Run[]): string {
  return pipeline(item, runs)
    .map((station) => `${station.key}:${station.state}`)
    .join(' ')
}

function run(step: string, tokens = 100, cost = 0.5, kind: 'reported' | 'estimated' = 'reported'): Run {
  return {
    id: `r-${step}-${tokens}`,
    work_item_id: 'wi1',
    step,
    device_id: 'd',
    device_name: 'd',
    session_id: 's',
    model: '',
    status: 'succeeded',
    started_at: '2026-12-01T00:00:00Z',
    finished_at: null,
    usage: {
      input_tokens: tokens,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      estimated_cost_usd: cost,
      wall_seconds: 1,
      cost_kind: kind,
    },
    context_tokens: 0,
    result: {},
    error: '',
  }
}

const planned = { plan_rounds: 1 }

describe('pipeline stations', () => {
  it('leaves the plan stations out of a ready slice and of a slice', () => {
    expect(pipeline(input()).map((s) => s.key)).toEqual(['implement', 'review', 'ci', 'merge'])
    expect(pipeline(input({ parent_id: 'p', plan_rounds: 1 })).map((s) => s.key)).toEqual([
      'implement',
      'review',
      'ci',
      'merge',
    ])
  })

  it('has the plan stations for an idea', () => {
    expect(pipeline(input({ next_step: 'plan' })).map((s) => s.key)).toEqual([
      'plan',
      'approval',
      'implement',
      'review',
      'ci',
      'merge',
    ])
  })

  it('replaces the last four stations of a parent by the slices', () => {
    const list = pipeline(input({ phase: 'waiting_children', next_step: 'plan', ...planned, children_total: 3, children_done: 1 }))
    expect(list.map((s) => s.key)).toEqual(['plan', 'approval', 'slices'])
    const slices = list[2]
    expect(slices?.state).toBe('current')
    expect([slices?.merged, slices?.total]).toEqual([1, 3])
  })

  it('marks the slices done when all are merged', () => {
    const list = pipeline(input({ phase: 'waiting_children', next_step: 'plan', ...planned, children_total: 2, children_done: 2 }))
    expect(list[2]?.state).toBe('done')
  })
})

describe('pipeline phases', () => {
  const plan = { next_step: 'plan', ...planned }

  it.each([
    ['triage', input({ phase: 'triage', next_step: 'plan' }), 'plan:current approval:pending implement:pending review:pending ci:pending merge:pending'],
    ['queued for plan', input({ phase: 'ready', ...plan }), 'plan:current approval:pending implement:pending review:pending ci:pending merge:pending'],
    ['running plan', input({ phase: 'running', ...plan }), 'plan:current approval:pending implement:pending review:pending ci:pending merge:pending'],
    ['plan gate', input({ phase: 'waiting_owner', card_reason: 'plan_gate', ...plan }), 'plan:done approval:waiting implement:pending review:pending ci:pending merge:pending'],
    ['plan question', input({ phase: 'waiting_owner', card_reason: 'question', ...plan }), 'plan:waiting approval:pending implement:pending review:pending ci:pending merge:pending'],
    ['ready slice queued', input({ phase: 'ready' }), 'implement:current review:pending ci:pending merge:pending'],
    ['running implement', input(), 'implement:current review:pending ci:pending merge:pending'],
    ['running rework', input({ next_step: 'rework', rework_rounds: 2 }), 'implement:current review:pending ci:pending merge:pending'],
    ['waiting for the pre-checks CI', input({ phase: 'waiting_ci', next_step: 'precheck' }), 'implement:current review:pending ci:pending merge:pending'],
    ['running review', input({ next_step: 'review' }), 'implement:done review:current ci:pending merge:pending'],
    ['waiting for CI before the merge', input({ phase: 'waiting_ci', next_step: 'merge' }), 'implement:done review:done ci:current merge:pending'],
    ['merging', input({ phase: 'running', next_step: 'merge' }), 'implement:done review:done ci:done merge:current'],
    ['done', input({ phase: 'done', next_step: 'merge' }), 'implement:done review:done ci:done merge:done'],
    ['cancelled in review', input({ phase: 'cancelled', next_step: 'review' }), 'implement:done review:failed ci:pending merge:pending'],
    ['cancelled before the first run', input({ phase: 'cancelled' }), 'implement:failed review:pending ci:pending merge:pending'],
  ])('%s', (_name, item, expected) => {
    expect(states(item)).toBe(expected)
  })

  it('marks a done item with a plan done everywhere', () => {
    expect(states(input({ phase: 'done', next_step: 'merge', ...planned }))).toBe(
      'plan:done approval:done implement:done review:done ci:done merge:done',
    )
  })

  it('marks a done parent done everywhere', () => {
    expect(states(input({ phase: 'done', next_step: 'plan', ...planned, children_total: 2, children_done: 2 }))).toBe(
      'plan:done approval:done slices:done',
    )
  })
})

describe('pipeline card reasons', () => {
  const at = (reason: string, next_step: string): string => states(input({ phase: 'waiting_owner', card_reason: reason, next_step }))

  it.each<[string, string, string]>([
    ['question', 'implement', 'implement:waiting review:pending ci:pending merge:pending'],
    ['budget', 'implement', 'implement:failed review:pending ci:pending merge:pending'],
    ['attempts', 'review', 'implement:done review:failed ci:pending merge:pending'],
    ['rework_cap', 'rework', 'implement:failed review:pending ci:pending merge:pending'],
    ['unavailable', 'precheck', 'implement:failed review:pending ci:pending merge:pending'],
    ['unavailable', 'merge', 'implement:done review:done ci:failed merge:pending'],
    ['question', 'merge', 'implement:done review:done ci:done merge:waiting'],
  ])('%s at %s', (reason, step, expected) => {
    expect(at(reason, step)).toBe(expected)
  })

  it('shows a card on a parent at the slices station', () => {
    const list = pipeline(input({ phase: 'waiting_owner', card_reason: 'question', next_step: 'plan', ...planned, children_total: 2 }))
    expect(list.map((s) => `${s.key}:${s.state}`)).toEqual(['plan:done', 'approval:done', 'slices:waiting'])
  })

  it('keeps an unknown reason as stopped', () => {
    expect(at('something_new', 'implement')).toBe('implement:failed review:pending ci:pending merge:pending')
  })
})

describe('pipeline numbers', () => {
  it('counts rework rounds on the review station', () => {
    const list = pipeline(input({ next_step: 'review', rework_rounds: 2 }))
    expect(list.map((s) => s.rework)).toEqual([0, 2, 0, 0])
  })

  it('sums runs and usage per station, rework with implement', () => {
    const list = pipeline(input({ next_step: 'merge', phase: 'waiting_ci' }), [
      run('implement', 100, 1),
      run('rework', 50, 0.5, 'estimated'),
      run('review', 10, 0.1),
    ])
    const implement = list[0]
    expect(implement?.runs).toBe(2)
    expect(implement?.usage?.input_tokens).toBe(150)
    expect(implement?.usage?.estimated_cost_usd).toBeCloseTo(1.5)
    expect(implement?.usage?.cost_kind).toBe('estimated')
    expect(list[1]?.runs).toBe(1)
    expect(list[2]?.usage).toBeNull()
  })

  it('has no usage without runs', () => {
    expect(pipeline(input()).every((s) => s.runs === 0 && s.usage === null)).toBe(true)
  })

  it('finds the plan stage from a plan run or a plan', () => {
    const keys = (item: PipelineInput, runs?: Run[]): StationKey[] => pipeline(item, runs).map((s) => s.key)
    expect(keys(input({ phase: 'ready' }), [run('plan')])).toContain('plan')
    expect(keys({ ...input(), plan: { round: 1 } })).toContain('approval')
  })

  it('names only the five states', () => {
    const seen = new Set<StationState>()
    for (const item of [input(), input({ phase: 'done' }), input({ phase: 'cancelled' }), input({ phase: 'waiting_owner', card_reason: 'question' }), input({ phase: 'waiting_owner', card_reason: 'budget' })]) {
      for (const station of pipeline(item)) seen.add(station.state)
    }
    expect([...seen].sort()).toEqual(['current', 'done', 'failed', 'pending', 'waiting'])
  })
})
