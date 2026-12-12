import type { Check, Device, WorkItem } from '../api/types'
import { t, type MessageKey } from '../i18n'
import { serverText } from './servertext'

// The server sends stable keys. A key the app does not know is shown as it came.
function lookup(table: Record<string, MessageKey>, value: string): string {
  const key = Object.hasOwn(table, value) ? table[value] : undefined
  return key ? t(key) : value
}

const stepKeys: Record<string, MessageKey> = {
  plan: 'step.plan',
  implement: 'step.implement',
  precheck: 'step.precheck',
  review: 'step.review',
  rework: 'step.rework',
  merge: 'step.merge',
  session_read: 'step.sessionRead',
  session_write: 'step.sessionWrite',
  learnings: 'step.learnings',
  resign: 'step.resign',
}

export function stepLabel(step: string): string {
  return lookup(stepKeys, step)
}

/** The label of a run: the id of the step for an own step of a pipeline, else the name of its kind. */
export function runStepLabel(run: { step: string; step_id?: string }): string {
  if ((run.step === 'session_read' || run.step === 'session_write') && run.step_id) return run.step_id
  return stepLabel(run.step)
}

const reasonKeys: Record<string, MessageKey> = {
  question: 'reason.question',
  budget: 'reason.budget',
  attempts: 'reason.attempts',
  rework_cap: 'reason.rework_cap',
  unavailable: 'reason.unavailable',
  plan_gate: 'reason.plan_gate',
  commit_signature: 'reason.commit_signature',
  commit_subject: 'reason.commit_subject',
  branch_ready: 'reason.branch_ready',
  concept_stale: 'reason.concept_stale',
  pipeline_stale: 'reason.pipeline_stale',
  learning_proposals: 'reason.learning_proposals',
}

export function reasonLabel(reason: string): string {
  return lookup(reasonKeys, reason)
}

/** Reasons where the usual answer is to let the work go on. */
export function isContinueReason(reason: string): boolean {
  return ['budget', 'attempts', 'rework_cap', 'unavailable'].includes(reason)
}

/** Phase and next step as one readable status. */
export function statusText(
  item: Pick<WorkItem, 'phase' | 'next_step' | 'card_reason'> &
    Partial<Pick<WorkItem, 'waits_for' | 'children_total' | 'children_done' | 'wait_msg'>>,
): string {
  const step = item.next_step ? stepLabel(item.next_step) : ''
  switch (item.phase) {
    case 'triage':
      return t('phase.triage')
    case 'ready':
      if (item.waits_for && item.waits_for.length > 0) {
        return t('phase.waitingDependencies', { count: item.waits_for.length })
      }
      // No device offers the signing key of the profile. The server says which one.
      if (item.wait_msg) return serverText(item.wait_msg, t('phase.waitingForKey'))
      return step ? t('phase.readyFor', { step }) : t('phase.ready')
    case 'waiting_children':
      return t('phase.waitingChildren', { done: item.children_done ?? 0, total: item.children_total ?? 0 })
    case 'running':
      return step ? t('phase.runningStep', { step }) : t('phase.running')
    case 'waiting_ci':
      return step ? t('phase.waitingCiThen', { step }) : t('phase.waitingCi')
    case 'waiting_owner':
      return item.card_reason
        ? t('phase.waitingOwnerFor', { reason: reasonLabel(item.card_reason) })
        : t('phase.waitingOwner')
    case 'done':
      return t('phase.done')
    case 'cancelled':
      return t('phase.cancelled')
    default:
      return step ? `${item.phase}, ${step}` : item.phase
  }
}

/** The tone picks the badge colour. The text always carries the meaning as well. */
export type Tone = 'neutral' | 'active' | 'good' | 'warn' | 'bad'

export function phaseTone(phase: string): Tone {
  switch (phase) {
    case 'running':
      return 'active'
    case 'waiting_owner':
      return 'warn'
    case 'done':
      return 'good'
    case 'cancelled':
      return 'bad'
    default:
      return 'neutral'
  }
}

const runKeys: Record<string, MessageKey> = {
  running: 'run.running',
  succeeded: 'run.succeeded',
  failed: 'run.failed',
  lost: 'run.lost',
  over_budget: 'run.over_budget',
  cancelled: 'run.cancelled',
}

export function runLabel(status: string): string {
  return lookup(runKeys, status)
}

export function runTone(status: string): Tone {
  switch (status) {
    case 'running':
      return 'active'
    case 'succeeded':
      return 'good'
    case 'failed':
    case 'lost':
      return 'bad'
    case 'over_budget':
    case 'cancelled':
      return 'warn'
    default:
      return 'neutral'
  }
}

const verdictKeys: Record<string, MessageKey> = {
  approve: 'verdict.approve',
  rework: 'verdict.rework',
}

export function verdictLabel(verdict: string): string {
  return lookup(verdictKeys, verdict)
}

/** A question is ordinary work. Every other reason means something went off the path. */
export function reasonTone(reason: string): Tone {
  return reason === 'question' || reason === 'learning_proposals' ? 'active' : 'warn'
}

export function deviceState(device: Pick<Device, 'online' | 'revoked'>): { text: string; tone: Tone } {
  if (device.revoked) return { text: t('device.state.revoked'), tone: 'bad' }
  return device.online
    ? { text: t('device.state.online'), tone: 'good' }
    : { text: t('device.state.offline'), tone: 'neutral' }
}

const checkKeys: Record<string, MessageKey> = {
  git: 'check.git',
  claude: 'check.claude',
  claude_login: 'check.claude_login',
  knowledge: 'check.knowledge',
  sandbox: 'check.sandbox',
  signing: 'check.signing',
  mise: 'check.mise',
  container_runtime: 'check.container_runtime',
}

/** The label of a requirement. An id the app does not know is shown as the id. */
export function checkLabel(id: string): string {
  return lookup(checkKeys, id)
}

export interface CheckRow extends Check {
  label: string
}

/**
 * The requirement rows of a device. A runner that predates the checks sends none: then
 * the version fields of the inventory stand in, and an empty version counts as missing.
 */
export function deviceChecks(device: Pick<Device, 'inventory'>): { rows: CheckRow[]; legacy: boolean } {
  const checks = device.inventory.checks ?? []
  if (checks.length > 0) {
    return { rows: checks.map((check) => ({ ...check, label: checkLabel(check.id) })), legacy: false }
  }
  const inventory = device.inventory
  const fields: [string, string][] = [
    ['git', inventory.git_version],
    ['claude', inventory.claude_version],
    ['mise', inventory.mise_version],
  ]
  return {
    legacy: true,
    rows: fields.map(([id, version]) => ({
      id,
      label: checkLabel(id),
      required: true,
      ok: version !== '',
      version,
    })),
  }
}

/** True when a required check of the device failed. Only reported checks count. */
export function requirementsMissing(device: Pick<Device, 'inventory'>): boolean {
  return (device.inventory.checks ?? []).some((check) => check.required && !check.ok)
}

/** True when the device reported the commit signing check and it failed. */
export function signingFailed(device: Pick<Device, 'inventory'>): boolean {
  return (device.inventory.checks ?? []).some((check) => check.id === 'signing' && !check.ok)
}

export function priorityLabel(priority: number): string {
  const keys: MessageKey[] = ['priority.low', 'priority.normal', 'priority.high']
  const key = keys[priority]
  return key ? t(key) : String(priority)
}

/** What the owner thinks in. The filter of the work list uses these five groups. */
export type StateGroup = 'needs_me' | 'running' | 'waiting' | 'done' | 'cancelled'

/**
 * Maps a phase to its group. Queued, not yet triaged and parents that wait for slices are
 * waiting. A phase the app does not know counts as waiting.
 */
export function stateGroup(phase: string): StateGroup {
  switch (phase) {
    case 'waiting_owner':
      return 'needs_me'
    case 'running':
    case 'waiting_ci':
      return 'running'
    case 'done':
      return 'done'
    case 'cancelled':
      return 'cancelled'
    default:
      return 'waiting'
  }
}

export function isFinished(phase: string): boolean {
  return phase === 'done' || phase === 'cancelled'
}
