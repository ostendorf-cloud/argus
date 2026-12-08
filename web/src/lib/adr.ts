import type { ADRProposal, Decision } from '../api/types'
import { t } from '../i18n'
import type { Tone } from './status'

/** The longest title of a record, in characters. The server enforces the same limit. */
export const MAX_ADR_TITLE = 120
/** The longest context, decision and consequences text, in characters. */
export const MAX_ADR_TEXT = 8000

/** The number of a record as it is written: ADR-0007. It counts per scope. */
export function adrNumber(number: number): string {
  return `ADR-${String(number).padStart(4, '0')}`
}

/** The status of a record in the active locale. A status the app does not know shows as it is. */
export function adrStatusText(status: string): string {
  switch (status) {
    case 'proposed':
      return t('adr.status.proposed')
    case 'accepted':
      return t('adr.status.accepted')
    case 'superseded':
      return t('adr.status.superseded')
    case 'rejected':
      return t('adr.status.rejected')
    default:
      return status
  }
}

/** The state of a proposal at the plan gate after the owner decided. */
export function proposalStateText(state: string): string {
  switch (state) {
    case 'accepted':
      return t('plan.adr.state.accepted')
    case 'rejected':
      return t('plan.adr.state.rejected')
    case 'discarded':
      return t('plan.adr.state.discarded')
    default:
      return state
  }
}

export function adrTone(status: string): Tone {
  switch (status) {
    case 'accepted':
      return 'good'
    case 'proposed':
      return 'warn'
    default:
      return 'neutral'
  }
}

/** The first line of a text, cut to the length of a title. */
export function titleOf(text: string): string {
  const line = (text.split('\n').find((candidate) => candidate.trim() !== '') ?? '').trim()
  if (line.length <= MAX_ADR_TITLE) return line
  const cut = line.slice(0, MAX_ADR_TITLE - 3)
  const space = cut.lastIndexOf(' ')
  return `${(space > MAX_ADR_TITLE / 2 ? cut.slice(0, space) : cut).trimEnd()}...`
}

/**
 * The form of a record that promotes a decision. The question becomes the title and the
 * context, the answer becomes the decision. The owner edits all of it before saving.
 */
export function draftFromDecision(decision: Pick<Decision, 'question' | 'answer'>, question: string): ADRProposal {
  return {
    title: titleOf(question || decision.question),
    context: (question || decision.question).trim(),
    decision: decision.answer.trim(),
    consequences: '',
  }
}

export function emptyProposal(): ADRProposal {
  return { title: '', context: '', decision: '', consequences: '' }
}

/** True when the text fits the limits the server checks: a title and a decision, both bounded. */
export function proposalProblem(draft: ADRProposal): 'title' | 'decision' | 'long' | null {
  if (draft.title.trim() === '' || draft.title.length > MAX_ADR_TITLE) return 'title'
  if (draft.decision.trim() === '') return 'decision'
  if ([draft.context, draft.decision, draft.consequences].some((text) => text.length > MAX_ADR_TEXT)) return 'long'
  return null
}
