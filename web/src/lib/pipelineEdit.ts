import type { PipelineEdit, PipelineProblem, PipelineStep } from '../api/types'

// The rules of the pipeline editor. They mirror the order rules of the server so that the form
// offers only moves that keep a pipeline valid. The server checks every definition again and
// has the last word: its problems are shown next to the fields.

export type PipelineKind = 'refinement' | 'development'

/** A step of the form. The key is for the list only and never sent. */
export interface EditStep extends PipelineStep {
  key: number
}

/** The form: everything the owner edits. */
export interface EditForm {
  name: string
  kind: PipelineKind
  description: string
  steps: EditStep[]
}

export const PIPELINE_NAME_PATTERN = /^[a-z]([a-z0-9-]{0,38}[a-z0-9])?$/
export const STEP_ID_PATTERN = /^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$/

/** The fixed steps a pipeline of the kind may not leave out. */
export const REQUIRED_KINDS: Record<PipelineKind, string[]> = {
  development: ['implement', 'precheck', 'review', 'merge'],
  refinement: ['plan'],
}

let counter = 0

/** A key that is new in this page. */
export function nextKey(): number {
  counter += 1
  return counter
}

/** True for a step kind that runs a session, so it has a model and an effort. */
export function runsSession(kind: string): boolean {
  return kind === 'plan' || kind === 'implement' || kind === 'rework' || kind === 'review' || kind === 'session'
}

/** True when the form may remove the step: an own step or the rework step. */
export function removable(kind: PipelineKind, step: PipelineStep): boolean {
  return step.kind === 'session' || (kind === 'development' && step.kind === 'rework')
}

export function withKey(step: PipelineStep): EditStep {
  return { ...step, key: nextKey() }
}

/** The steps of a new pipeline of the kind: the fixed steps and nothing else. */
export function templateSteps(kind: PipelineKind): EditStep[] {
  return REQUIRED_KINDS[kind].map((k) => withKey({ id: k, kind: k }))
}

/**
 * True when the order of the steps breaks no rule of the server. A step that is missing breaks
 * no order rule here: the pipeline is then incomplete, which the form prevents by not offering
 * to remove a fixed step.
 */
export function orderOk(kind: PipelineKind, steps: PipelineStep[]): boolean {
  const at = (k: string): number => steps.findIndex((s) => s.kind === k)
  if (kind === 'refinement') {
    const plan = at('plan')
    return steps.every((s, i) => (s.kind === 'plan' ? true : s.kind === 'session' && s.access !== 'write' && (plan < 0 || plan < i)))
  }
  const [implement, precheck, review, merge, rework] = [at('implement'), at('precheck'), at('review'), at('merge'), at('rework')]
  const chain = [implement, precheck, review, merge].filter((i) => i >= 0)
  if (chain.some((value, i) => i > 0 && value <= (chain[i - 1] ?? -1))) return false
  if (merge >= 0 && merge !== steps.length - 1) return false
  if (rework >= 0 && ((implement >= 0 && rework < implement) || (merge >= 0 && rework > merge))) return false
  return steps.every((s, i) => {
    if (s.kind !== 'session') return true
    if (implement >= 0 && i < implement) return false
    if (merge >= 0 && i > merge) return false
    return !(s.access === 'write' && precheck >= 0 && i > precheck)
  })
}

/** True when the step at index may move by delta (-1 up, 1 down) and the order stays valid. */
export function canMove(kind: PipelineKind, steps: PipelineStep[], index: number, delta: -1 | 1): boolean {
  const to = index + delta
  if (to < 0 || to >= steps.length) return false
  const copy = steps.slice()
  const moved = copy[index]
  const other = copy[to]
  if (!moved || !other) return false
  copy[index] = other
  copy[to] = moved
  return orderOk(kind, copy)
}

/** The index where a new own step goes: before the merge step, or at the end. */
export function ownInsertIndex(kind: PipelineKind, steps: PipelineStep[]): number {
  if (kind === 'refinement') return steps.length
  const merge = steps.findIndex((s) => s.kind === 'merge')
  return merge < 0 ? steps.length : merge
}

/** An id that no step uses yet, built from the base. */
export function freeStepId(steps: PipelineStep[], base: string): string {
  const used = new Set(steps.map((s) => s.id))
  if (!used.has(base)) return base
  for (let n = 2; ; n++) {
    const id = `${base}-${n}`
    if (!used.has(id)) return id
  }
}

/** A new own step: it only reads and reports notes, the safest start. */
export function newOwnStep(steps: PipelineStep[]): EditStep {
  return withKey({ id: freeStepId(steps, 'check'), kind: 'session', brief: '', access: 'read', result: 'notes' })
}

/** The rework step of a development pipeline goes before the merge step. */
export function newReworkStep(steps: PipelineStep[]): EditStep {
  return withKey({ id: freeStepId(steps, 'rework'), kind: 'rework' })
}

/**
 * The steps of the other kind: the fixed steps of the new kind, with the own steps kept. In a
 * refinement pipeline an own step may only read.
 */
export function switchKind(kind: PipelineKind, steps: EditStep[]): EditStep[] {
  const own = steps.filter((s) => s.kind === 'session').map((s) => (kind === 'refinement' ? { ...s, access: 'read' } : s))
  const fixed = templateSteps(kind)
  const ownAt = ownInsertIndex(kind, fixed)
  return [...fixed.slice(0, ownAt), ...own, ...fixed.slice(ownAt)]
}

/** The request body for the preview and the save. Empty values are left out. */
export function toEdit(form: EditForm, base: string): PipelineEdit {
  return {
    name: form.name.trim(),
    kind: form.kind,
    description: form.description,
    base,
    steps: form.steps.map((step) => {
      const out: PipelineStep = { id: step.id, kind: step.kind }
      for (const field of ['provider', 'model', 'effort', 'instructions', 'brief', 'access', 'result'] as const) {
        const value = step[field]
        if (value !== undefined && value !== '') out[field] = value
      }
      return out
    }),
  }
}

/** The form for a definition from the server. */
export function toForm(source: { name: string; kind: string; description: string; steps: PipelineStep[] }): EditForm {
  return {
    name: source.name,
    kind: source.kind === 'refinement' ? 'refinement' : 'development',
    description: source.description,
    steps: source.steps.map(withKey),
  }
}

/**
 * The problems by field. A problem of a whole step has the field "steps[i]", it goes under the
 * key "steps[i]". A problem of the whole definition has the key "".
 */
export function problemsByField(problems: PipelineProblem[] | null): Map<string, string[]> {
  const out = new Map<string, string[]>()
  for (const p of problems ?? []) out.set(p.field, [...(out.get(p.field) ?? []), p.message])
  return out
}
