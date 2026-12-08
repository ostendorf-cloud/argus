import type { CostKind, Run, Usage, WorkItem } from '../api/types'

// The pipeline line of a work item: the stations it walks through and where it stands.
// The mapping is a pure function of the data the API gives. The list has no runs, so the
// runs are optional: without them a station has no usage.

export type StationKey = 'plan' | 'approval' | 'implement' | 'review' | 'ci' | 'merge' | 'slices'

/**
 * done: passed. current: work happens or is queued here. waiting: the owner has to decide.
 * failed: stopped here, by a card about something that went off the path or by a cancel.
 * pending: not reached yet.
 */
export type StationState = 'done' | 'current' | 'waiting' | 'failed' | 'pending'

export interface Station {
  key: StationKey
  state: StationState
  /** Runs of the steps that belong to the station. Zero without the runs of the item. */
  runs: number
  /** The summed usage of those runs, null when there are none. */
  usage: Usage | null
  /** Rework rounds, on the review station only. */
  rework: number
  /** Merged slices and all slices, on the slices station only. */
  merged: number
  total: number
}

export type PipelineInput = Pick<
  WorkItem,
  'phase' | 'next_step' | 'card_reason' | 'rework_rounds' | 'plan_rounds' | 'parent_id' | 'children_total' | 'children_done'
> & { plan?: unknown }

/** The steps of a run, by the station they belong to. A rework is the implement step again. */
const stationSteps: Partial<Record<StationKey, string[]>> = {
  plan: ['plan'],
  implement: ['implement', 'rework'],
  review: ['review'],
}

/** A card about a plain question is ordinary work. The other reasons mean the item left the path. */
const waitingReasons = ['', 'question', 'plan_gate']

/**
 * True when the item goes through the plan step. A slice and a ready slice skip it: a slice has
 * a parent, and a ready slice was created with its plan, so it never had a plan round.
 */
function hasPlanStage(item: PipelineInput, runs: Run[] | null | undefined): boolean {
  if (item.parent_id !== '') return false
  return (
    item.next_step === 'plan' ||
    item.plan_rounds > 0 ||
    item.children_total > 0 ||
    (item.plan !== undefined && item.plan !== null) ||
    (runs ?? []).some((run) => run.step === 'plan')
  )
}

/** The station the item stands at, and in which state. Phase done and cancelled are handled by the caller. */
function cursor(item: PipelineInput, keys: StationKey[]): { key: StationKey; state: StationState } {
  const first = keys[0] as StationKey
  const waiting: StationState = waitingReasons.includes(item.card_reason) ? 'waiting' : 'failed'
  const state: StationState = item.phase === 'waiting_owner' ? waiting : 'current'
  const parent = keys.includes('slices')
  const at = (key: StationKey, next: StationState = state): { key: StationKey; state: StationState } =>
    keys.includes(key) ? { key, state: next } : { key: first, state: next }

  if (item.phase === 'triage') return { key: first, state: 'current' }
  switch (item.next_step) {
    case 'plan':
      if (item.phase === 'waiting_owner' && item.card_reason === 'plan_gate') return at('approval', 'waiting')
      return parent ? at('slices') : at('plan')
    case 'implement':
    case 'rework':
    // The pre-checks run on the change before the review. They count to the implement station.
    case 'precheck':
      return parent ? at('slices') : at('implement')
    case 'review':
      return parent ? at('slices') : at('review')
    case 'merge':
      if (parent) return at('slices')
      // CI is the gate of the merge. Once CI is green, the merge itself runs.
      if (item.phase === 'waiting_ci' || item.phase === 'ready' || item.card_reason === 'unavailable') return at('ci')
      return at('merge')
    default:
      return { key: first, state }
  }
}

function sumUsage(runs: Run[]): Usage | null {
  if (runs.length === 0) return null
  const total: Usage = {
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_creation_tokens: 0,
    estimated_cost_usd: 0,
    wall_seconds: 0,
    cost_kind: 'reported',
  }
  let kind: CostKind | null = null
  for (const run of runs) {
    total.input_tokens += run.usage.input_tokens
    total.output_tokens += run.usage.output_tokens
    total.cache_read_tokens += run.usage.cache_read_tokens
    total.cache_creation_tokens += run.usage.cache_creation_tokens
    total.estimated_cost_usd += run.usage.estimated_cost_usd
    total.wall_seconds += run.usage.wall_seconds
    kind = kind === null || kind === run.usage.cost_kind ? run.usage.cost_kind : 'estimated'
  }
  total.cost_kind = kind ?? 'reported'
  return total
}

/** The stations of a work item, left to right. */
export function pipeline(item: PipelineInput, runs?: Run[] | null): Station[] {
  const parent = item.children_total > 0
  const keys: StationKey[] = [
    ...(hasPlanStage(item, runs) ? (['plan', 'approval'] as const) : []),
    ...(parent ? (['slices'] as const) : (['implement', 'review', 'ci', 'merge'] as const)),
  ]

  const at = item.phase === 'done' || item.phase === 'cancelled' ? null : cursor(item, keys)
  // A cancelled item stopped where its next step was.
  const stopped = item.phase === 'cancelled' ? { ...cursor({ ...item, phase: 'running', card_reason: '' }, keys), state: 'failed' as const } : null
  const mark = at ?? stopped
  const markIndex = mark ? keys.indexOf(mark.key) : keys.length

  return keys.map((key, index) => {
    let state: StationState
    if (item.phase === 'done') state = 'done'
    else if (mark && index === markIndex) state = mark.state
    else state = index < markIndex ? 'done' : 'pending'

    // Slices that are all merged leave the station done even while the parent finishes.
    if (key === 'slices' && state === 'current' && item.children_total > 0 && item.children_done >= item.children_total) {
      state = 'done'
    }

    const own = (runs ?? []).filter((run) => (stationSteps[key] ?? []).includes(run.step))
    return {
      key,
      state,
      runs: own.length,
      usage: sumUsage(own),
      rework: key === 'review' ? item.rework_rounds : 0,
      merged: key === 'slices' ? item.children_done : 0,
      total: key === 'slices' ? item.children_total : 0,
    }
  })
}
