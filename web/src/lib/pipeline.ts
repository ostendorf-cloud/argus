import type { CostKind, PipelineStep, Run, Usage, WorkItem } from '../api/types'

// The pipeline line of a work item: the stations it walks through and where it stands.
// The mapping is a pure function of the data the API gives. The list has no runs, so the
// runs are optional: without them a station has no usage.

export type StationKey =
  | 'plan'
  | 'approval'
  | 'implement'
  | 'checks'
  | 'review'
  | 'merge'
  | 'slices'
  /** An own step of the pipeline of the item, by the id of the step. */
  | `own:${string}`
  /** An own step of the refinement pipeline: it reads the plan before the plan approval. */
  | `check:${string}`

/** What an own step reported: its notes, or its findings. All text is plain text. */
export interface StationResult {
  summary: string
  findings: string[]
  verdict: string
}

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
  /** Rework rounds, on the implement station only. */
  rework: number
  /** True on the merge station while it waits for the CI gate right before the merge. */
  waitingCi: boolean
  /** Merged slices and all slices, on the slices station only. */
  merged: number
  total: number
  /** The id of the step, on an own station only. */
  label: string
  /** What the last finished run of an own step reported, null without one. */
  result: StationResult | null
  /**
   * True on a check of the refinement pipeline whose last run did not finish. The check blocked
   * nothing: the plan went on and its gate opened anyway. The state is "failed" all the same.
   */
  checkFailed: boolean
}

export type PipelineInput = Pick<
  WorkItem,
  'phase' | 'next_step' | 'card_reason' | 'rework_rounds' | 'plan_rounds' | 'parent_id' | 'children_total' | 'children_done'
> & { plan?: { state: string } | null; stage?: string }

/** The stations of a development pipeline in the order of its steps. A rework step is part of implement. */
function developmentKeys(steps: PipelineStep[] | null | undefined): StationKey[] {
  const fixed: StationKey[] = ['implement', 'checks', 'review', 'merge']
  if (!steps || steps.length === 0) return fixed
  const out: StationKey[] = []
  for (const step of steps) {
    if (step.kind === 'implement') out.push('implement')
    else if (step.kind === 'precheck') out.push('checks')
    else if (step.kind === 'review') out.push('review')
    else if (step.kind === 'merge') out.push('merge')
    else if (step.kind === 'session') out.push(`own:${step.id}`)
  }
  return fixed.every((key) => out.includes(key)) ? out : fixed
}

/** The runs of an own step. */
function ownRuns(runs: Run[] | null | undefined, id: string): Run[] {
  return (runs ?? []).filter((run) => (run.step === 'session_read' || run.step === 'session_write') && run.step_id === id)
}

/**
 * The runs of an own step of the refinement pipeline. The server prefixes the step id of such a run,
 * so a step of a development pipeline with the same id is never counted here.
 */
function checkRuns(runs: Run[] | null | undefined, id: string): Run[] {
  return (runs ?? []).filter((run) => run.step === 'session_read' && run.step_id === `refine:${id}`)
}

function lastResult(runs: Run[]): StationResult | null {
  const done = runs.filter((run) => run.status === 'succeeded')
  const last = done[done.length - 1]
  if (!last) return null
  const { summary, findings, verdict } = last.result
  return { summary: summary ?? '', findings: findings ?? [], verdict: verdict ?? '' }
}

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
  // An own step that reads the plan runs while the plan waits for its checks. It is not the
  // own step of a development pipeline: the plan of such an item is not decided yet.
  const checking =
    item.next_step === 'session_read' && item.plan?.state === 'proposed' && keys.includes(`check:${item.stage ?? ''}`)
  const first = keys[0] as StationKey
  const waiting: StationState = waitingReasons.includes(item.card_reason) ? 'waiting' : 'failed'
  const state: StationState = item.phase === 'waiting_owner' ? waiting : 'current'
  const parent = keys.includes('slices')
  const at = (key: StationKey, next: StationState = state): { key: StationKey; state: StationState } =>
    keys.includes(key) ? { key, state: next } : { key: first, state: next }

  if (item.phase === 'triage') return { key: first, state: 'current' }
  if (checking) return at(`check:${item.stage ?? ''}`)
  switch (item.next_step) {
    case 'plan':
      if (item.phase === 'waiting_owner' && item.card_reason === 'plan_gate') return at('approval', 'waiting')
      return parent ? at('slices') : at('plan')
    case 'implement':
    case 'rework':
      return parent ? at('slices') : at('implement')
    // CI and the pre-checks of the change, after an implement or a rework run.
    case 'precheck':
      return parent ? at('slices') : at('checks')
    case 'review':
      return parent ? at('slices') : at('review')
    case 'session_read':
    case 'session_write':
      return parent ? at('slices') : at(`own:${item.stage ?? ''}`)
    case 'merge':
      // The CI gate right before the merge belongs to the merge station.
      return parent ? at('slices') : at('merge')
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

/**
 * True when the rework that is due came from the checks and not from a review. The runs tell:
 * a review run with the verdict rework after the last implement or rework run means the review.
 * Without runs there is no way to know, so nothing is claimed.
 */
function checksFailed(runs: Run[] | null | undefined): boolean {
  const sorted = [...(runs ?? [])]
    .filter((run) => ['implement', 'rework', 'review'].includes(run.step))
    .sort((a, b) => a.started_at.localeCompare(b.started_at))
  const last = sorted[sorted.length - 1]
  if (!last) return false
  // A failed session run is a retry of the same step. It says nothing about the checks.
  return last.step !== 'review' && last.status === 'succeeded'
}

/** The stations of a work item, left to right. */
export function pipeline(
  item: PipelineInput,
  runs?: Run[] | null,
  steps?: PipelineStep[] | null,
  checks?: PipelineStep[] | null,
): Station[] {
  const parent = item.children_total > 0
  const checkKeys = (checks ?? []).filter((step) => step.kind === 'session').map((step): StationKey => `check:${step.id}`)
  const keys: StationKey[] = [
    ...(hasPlanStage(item, runs) ? (['plan', ...checkKeys, 'approval'] as StationKey[]) : []),
    ...(parent ? (['slices'] as const) : developmentKeys(steps)),
  ]

  const at = item.phase === 'done' || item.phase === 'cancelled' ? null : cursor(item, keys)
  // A cancelled item stopped where its next step was. A cancel clears the card, so the plan tells
  // whether it stood at the plan gate: a plan that waits for the decision, or a plan gate card.
  const atGate = item.card_reason === 'plan_gate' || item.plan?.state === 'proposed'
  const stopped =
    item.phase === 'cancelled'
      ? {
          ...cursor(
            atGate && item.next_step === 'plan'
              ? { ...item, phase: 'waiting_owner', card_reason: 'plan_gate' }
              : { ...item, phase: 'running', card_reason: '' },
            keys,
          ),
          state: 'failed' as const,
        }
      : null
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

    // A red check sent the item back: the checks failed and the implement station works again.
    if (key === 'checks' && item.next_step === 'rework' && item.phase !== 'done' && item.phase !== 'cancelled' && checksFailed(runs)) {
      state = 'failed'
    }

    const ownId = key.startsWith('own:') ? key.slice(4) : key.startsWith('check:') ? key.slice(6) : null
    const own =
      ownId === null
        ? (runs ?? []).filter((run) => (stationSteps[key] ?? []).includes(run.step))
        : key.startsWith('check:')
          ? checkRuns(runs, ownId)
          : ownRuns(runs, ownId)
    // A check whose last run did not finish blocked nothing, but it did not check the plan.
    let checkFailed = false
    if (key.startsWith('check:') && state === 'done' && own.length > 0 && own[own.length - 1]?.status !== 'succeeded') {
      state = 'failed'
      checkFailed = true
    }
    return {
      key,
      state,
      label: ownId ?? '',
      result: ownId !== null ? lastResult(own) : null,
      checkFailed,
      runs: own.length,
      usage: sumUsage(own),
      rework: key === 'implement' ? item.rework_rounds : 0,
      waitingCi:
        key === 'merge' && state === 'current' && item.next_step === 'merge' && (item.phase === 'waiting_ci' || item.phase === 'ready'),
      merged: key === 'slices' ? item.children_done : 0,
      total: key === 'slices' ? item.children_total : 0,
    }
  })
}
