import type { WorkItem } from '../api/types'

const stepNames: Record<string, string> = {
  implement: 'implement',
  precheck: 'pre-checks',
  review: 'review',
  rework: 'rework',
  merge: 'merge',
}

export function stepLabel(step: string): string {
  return stepNames[step] ?? step
}

const reasonNames: Record<string, string> = {
  question: 'Question',
  budget: 'Budget',
  attempts: 'Attempts',
  rework_cap: 'Rework cap',
  unavailable: 'Unavailable',
}

export function reasonLabel(reason: string): string {
  return reasonNames[reason] ?? reason
}

/** Reasons where the usual answer is to let the work go on. */
export function isContinueReason(reason: string): boolean {
  return ['budget', 'attempts', 'rework_cap', 'unavailable'].includes(reason)
}

/** Phase and next step as one readable status. */
export function statusText(item: Pick<WorkItem, 'phase' | 'next_step' | 'card_reason'>): string {
  const step = item.next_step ? stepLabel(item.next_step) : ''
  switch (item.phase) {
    case 'triage':
      return 'In triage'
    case 'ready':
      return step ? `Queued for ${step}` : 'Queued'
    case 'running':
      return step ? `Running ${step}` : 'Running'
    case 'waiting_ci':
      return step ? `Waiting for CI, then ${step}` : 'Waiting for CI'
    case 'waiting_owner':
      return item.card_reason
        ? `Waiting for you: ${reasonLabel(item.card_reason).toLowerCase()}`
        : 'Waiting for you'
    case 'done':
      return 'Done'
    case 'cancelled':
      return 'Cancelled'
    default:
      return step ? `${item.phase}, next ${step}` : item.phase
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

/** A question is ordinary work. Every other reason means something went off the path. */
export function reasonTone(reason: string): Tone {
  return reason === 'question' ? 'active' : 'warn'
}

export function deviceState(device: { online: boolean; revoked: boolean }): { text: string; tone: Tone } {
  if (device.revoked) return { text: 'Revoked', tone: 'bad' }
  return device.online ? { text: 'Online', tone: 'good' } : { text: 'Offline', tone: 'neutral' }
}

export function priorityLabel(priority: number): string {
  return ['Low', 'Normal', 'High'][priority] ?? String(priority)
}

export function isFinished(phase: string): boolean {
  return phase === 'done' || phase === 'cancelled'
}
