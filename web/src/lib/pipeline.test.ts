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

let clock = 0

function run(step: string, tokens = 100, cost = 0.5, kind: 'reported' | 'estimated' = 'reported', fields: Partial<Run> = {}): Run {
  clock++
  return {
    id: `r-${step}-${tokens}-${clock}`,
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
    started_at: new Date(Date.UTC(2026, 11, 1, 0, clock)).toISOString(),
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
    ...fields,
  }
}

const planned = { plan_rounds: 1 }
const tail = 'implement:pending checks:pending review:pending merge:pending'

describe('pipeline stations', () => {
  it('leaves the plan stations out of a ready slice and of a slice', () => {
    const keys = ['implement', 'checks', 'review', 'merge']
    expect(pipeline(input()).map((s) => s.key)).toEqual(keys)
    expect(pipeline(input({ parent_id: 'p', plan_rounds: 1 })).map((s) => s.key)).toEqual(keys)
  })

  it('has the plan stations for an idea', () => {
    expect(pipeline(input({ next_step: 'plan' })).map((s) => s.key)).toEqual([
      'plan',
      'approval',
      'implement',
      'checks',
      'review',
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
    ['triage', input({ phase: 'triage', next_step: 'plan' }), `plan:current approval:pending ${tail}`],
    ['queued for plan', input({ phase: 'ready', ...plan }), `plan:current approval:pending ${tail}`],
    ['running plan', input({ phase: 'running', ...plan }), `plan:current approval:pending ${tail}`],
    ['plan gate', input({ phase: 'waiting_owner', card_reason: 'plan_gate', ...plan }), `plan:done approval:waiting ${tail}`],
    ['plan question', input({ phase: 'waiting_owner', card_reason: 'question', ...plan }), `plan:waiting approval:pending ${tail}`],
    ['ready slice queued', input({ phase: 'ready' }), tail.replace('implement:pending', 'implement:current')],
    ['running implement', input(), 'implement:current checks:pending review:pending merge:pending'],
    ['running rework', input({ next_step: 'rework', rework_rounds: 2 }), 'implement:current checks:pending review:pending merge:pending'],
    ['waiting for CI of the change', input({ phase: 'waiting_ci', next_step: 'precheck' }), 'implement:done checks:current review:pending merge:pending'],
    ['running the pre-checks', input({ phase: 'running', next_step: 'precheck' }), 'implement:done checks:current review:pending merge:pending'],
    ['queued for review', input({ phase: 'ready', next_step: 'review' }), 'implement:done checks:done review:current merge:pending'],
    ['running review', input({ next_step: 'review' }), 'implement:done checks:done review:current merge:pending'],
    ['waiting for CI before the merge', input({ phase: 'waiting_ci', next_step: 'merge' }), 'implement:done checks:done review:done merge:current'],
    ['merging', input({ phase: 'running', next_step: 'merge' }), 'implement:done checks:done review:done merge:current'],
    ['done', input({ phase: 'done', next_step: 'merge' }), 'implement:done checks:done review:done merge:done'],
    ['cancelled in review', input({ phase: 'cancelled', next_step: 'review' }), 'implement:done checks:done review:failed merge:pending'],
    ['cancelled in the checks', input({ phase: 'cancelled', next_step: 'precheck' }), 'implement:done checks:failed review:pending merge:pending'],
    ['cancelled before the first run', input({ phase: 'cancelled' }), 'implement:failed checks:pending review:pending merge:pending'],
  ])('%s', (_name, item, expected) => {
    expect(states(item)).toBe(expected)
  })

  it('marks a done item with a plan done everywhere', () => {
    expect(states(input({ phase: 'done', next_step: 'merge', ...planned }))).toBe(
      'plan:done approval:done implement:done checks:done review:done merge:done',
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
    ['question', 'implement', 'implement:waiting checks:pending review:pending merge:pending'],
    ['budget', 'implement', 'implement:failed checks:pending review:pending merge:pending'],
    ['attempts', 'review', 'implement:done checks:done review:failed merge:pending'],
    ['rework_cap', 'rework', 'implement:failed checks:pending review:pending merge:pending'],
    ['unavailable', 'precheck', 'implement:done checks:failed review:pending merge:pending'],
    ['unavailable', 'merge', 'implement:done checks:done review:done merge:failed'],
    ['question', 'merge', 'implement:done checks:done review:done merge:waiting'],
  ])('%s at %s', (reason, step, expected) => {
    expect(at(reason, step)).toBe(expected)
  })

  it('shows a card on a parent at the slices station', () => {
    const list = pipeline(input({ phase: 'waiting_owner', card_reason: 'question', next_step: 'plan', ...planned, children_total: 2 }))
    expect(list.map((s) => `${s.key}:${s.state}`)).toEqual(['plan:done', 'approval:done', 'slices:waiting'])
  })

  it('keeps an unknown reason as stopped', () => {
    expect(at('something_new', 'implement')).toBe('implement:failed checks:pending review:pending merge:pending')
  })
})

describe('pipeline cancelled', () => {
  const cancelled = (fields: Partial<PipelineInput>): PipelineInput => input({ phase: 'cancelled', ...fields })

  it('stops the plan approval when the cancel came at the plan gate', () => {
    // The card is cleared by the cancel: the proposed plan tells.
    expect(states(cancelled({ next_step: 'plan', ...planned, plan: { state: 'proposed' } }))).toBe(`plan:done approval:failed ${tail}`)
    // A card that is still there tells as well.
    expect(states(cancelled({ next_step: 'plan', ...planned, card_reason: 'plan_gate' }))).toBe(`plan:done approval:failed ${tail}`)
  })

  it('stops the plan when the cancel came while the plan was written', () => {
    expect(states(cancelled({ next_step: 'plan', ...planned }))).toBe(`plan:failed approval:pending ${tail}`)
    expect(states(cancelled({ next_step: 'plan', ...planned, plan: { state: 'rejected' } }))).toBe(`plan:failed approval:pending ${tail}`)
  })

  it('stops the slices of a parent', () => {
    expect(states(cancelled({ next_step: 'plan', ...planned, children_total: 2, children_done: 1, plan: { state: 'approved' } }))).toBe(
      'plan:done approval:done slices:failed',
    )
  })

  it('stops the station of the next step in every later phase', () => {
    expect(states(cancelled({ next_step: 'rework' }))).toBe('implement:failed checks:pending review:pending merge:pending')
    expect(states(cancelled({ next_step: 'merge' }))).toBe('implement:done checks:done review:done merge:failed')
    expect(states(cancelled({ next_step: 'merge', card_reason: 'unavailable' }))).toBe('implement:done checks:done review:done merge:failed')
  })
})

describe('pipeline checks and rework', () => {
  it('marks the checks failed when a red check sent the item back to rework', () => {
    const item = input({ phase: 'ready', next_step: 'rework', rework_rounds: 1 })
    expect(states(item, [run('implement')])).toBe('implement:current checks:failed review:pending merge:pending')
    expect(states(item, [run('implement'), run('review', 1, 0, 'reported', { result: { verdict: 'rework' } }), run('rework')])).toBe(
      'implement:current checks:failed review:pending merge:pending',
    )
  })

  it('leaves the checks alone when the review asked for the rework', () => {
    const item = input({ phase: 'ready', next_step: 'rework', rework_rounds: 1 })
    const runs = [run('implement'), run('review', 1, 0, 'reported', { result: { verdict: 'rework' } })]
    expect(states(item, runs)).toBe('implement:current checks:pending review:pending merge:pending')
  })

  it('claims nothing about the checks without runs', () => {
    expect(states(input({ phase: 'ready', next_step: 'rework', rework_rounds: 1 }))).toBe(
      'implement:current checks:pending review:pending merge:pending',
    )
  })

  it('shows the wait for the CI gate on the merge station only', () => {
    const waiting = (item: PipelineInput): StationKey[] =>
      pipeline(item)
        .filter((s) => s.waitingCi)
        .map((s) => s.key)
    expect(waiting(input({ phase: 'waiting_ci', next_step: 'merge' }))).toEqual(['merge'])
    expect(waiting(input({ phase: 'running', next_step: 'merge' }))).toEqual([])
    expect(waiting(input({ phase: 'waiting_ci', next_step: 'precheck' }))).toEqual([])
  })
})

describe('pipeline numbers', () => {
  it('counts rework rounds on the implement station', () => {
    const list = pipeline(input({ next_step: 'review', rework_rounds: 2 }))
    expect(list.map((s) => s.rework)).toEqual([2, 0, 0, 0])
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
    expect(list[1]?.runs).toBe(0)
    expect(list[2]?.runs).toBe(1)
    expect(list[1]?.usage).toBeNull()
  })

  it('has no usage without runs', () => {
    expect(pipeline(input()).every((s) => s.runs === 0 && s.usage === null)).toBe(true)
  })

  it('finds the plan stage from a plan run or a plan', () => {
    const keys = (item: PipelineInput, runs?: Run[]): StationKey[] => pipeline(item, runs).map((s) => s.key)
    expect(keys(input({ phase: 'ready' }), [run('plan')])).toContain('plan')
    expect(keys({ ...input(), plan: { state: 'approved' } })).toContain('approval')
  })

  describe('checks of the refinement pipeline', () => {
    const checks = [
      { id: 'arch', kind: 'session', access: 'read', result: 'blocking' },
      { id: 'sizes', kind: 'session', access: 'read', result: 'notes' },
    ]
    const keys = (item: PipelineInput, runs?: Run[]): string =>
      pipeline(item, runs, null, checks)
        .map((s) => `${s.key}:${s.state}`)
        .join(' ')

    it('puts the own steps between the plan and the approval', () => {
      expect(keys(input({ next_step: 'plan', phase: 'running' }))).toBe(
        'plan:current check:arch:pending check:sizes:pending approval:pending implement:pending checks:pending review:pending merge:pending',
      )
    })

    it('stands at the step that runs while the plan waits for its checks', () => {
      const item = { ...input({ next_step: 'session_read', phase: 'running', plan_rounds: 1 }), plan: { state: 'proposed' }, stage: 'sizes' }
      expect(keys(item)).toBe(
        'plan:done check:arch:done check:sizes:current approval:pending implement:pending checks:pending review:pending merge:pending',
      )
    })

    it('leaves the stations of a plan without own steps as they are', () => {
      expect(pipeline(input({ next_step: 'plan' })).map((s) => s.key)).toEqual(['plan', 'approval', 'implement', 'checks', 'review', 'merge'])
    })

    it('shows the report of a check and marks one that failed', () => {
      const ok = run('session_read', 100, 0.5, 'reported', { step_id: 'refine:arch', result: { summary: 'Fine.', verdict: 'approve', findings: [] } })
      const bad = run('session_read', 100, 0.5, 'reported', { step_id: 'refine:sizes', status: 'failed' })
      const item = { ...input({ next_step: 'plan', phase: 'waiting_owner', card_reason: 'plan_gate', plan_rounds: 1 }), plan: { state: 'proposed' } }
      const stations = pipeline(item, [run('plan'), ok, bad], null, checks)
      expect(stations.find((s) => s.key === 'check:arch')?.result?.summary).toBe('Fine.')
      expect(stations.find((s) => s.key === 'check:sizes')?.state).toBe('failed')
      expect(stations.find((s) => s.key === 'approval')?.state).toBe('waiting')
    })

    it('does not count the own step of a development pipeline with the same id', () => {
      const item = { ...input({ next_step: 'merge', phase: 'waiting_ci', plan_rounds: 1 }), plan: { state: 'approved' } }
      const runs = [run('plan'), run('implement'), run('session_read', 100, 0.5, 'reported', { step_id: 'arch' })]
      const stations = pipeline(item, runs, null, checks)
      expect(stations.find((s) => s.key === 'check:arch')?.runs).toBe(0)
    })
  })

  it('names only the five states', () => {
    const seen = new Set<StationState>()
    for (const item of [input(), input({ phase: 'done' }), input({ phase: 'cancelled' }), input({ phase: 'waiting_owner', card_reason: 'question' }), input({ phase: 'waiting_owner', card_reason: 'budget' })]) {
      for (const station of pipeline(item)) seen.add(station.state)
    }
    expect([...seen].sort()).toEqual(['current', 'done', 'failed', 'pending', 'waiting'])
  })
})
