import type { ADRChoice, ADRProposal, SkillChoice, SkillProposal } from '../api/types'
import { proposalProblem } from './adr'

/**
 * What the owner picked for one proposal. The plan gate and the learnings of a finished work
 * item share it: empty means not decided yet.
 */
export type Choice = '' | 'accept' | 'edit' | 'reject'

/** The first draft of every proposal. An edit starts from the proposal as it is. */
export function adrDrafts(list: ADRProposal[]): ADRProposal[] {
  return list.map((proposal) => ({ ...proposal }))
}

export function skillDrafts(list: SkillProposal[]): string[] {
  return list.map((proposal) => proposal.text)
}

/** True while a proposal is picked for an edit whose draft is not valid. */
export function adrDraftInvalid(pick: Choice, draft: ADRProposal | undefined): boolean {
  return pick === 'edit' && (draft === undefined || proposalProblem(draft) !== null)
}

export function skillDraftInvalid(pick: Choice, text: string | undefined): boolean {
  return pick === 'edit' && (text ?? '').trim() === ''
}

/** The text of a record as the owner edited it. A global record names no slice. */
export function editedRecord(draft: ADRProposal, extra: Pick<ADRProposal, 'slice' | 'global'>): ADRProposal {
  return {
    title: draft.title.trim(),
    context: draft.context.trim(),
    decision: draft.decision.trim(),
    consequences: draft.consequences.trim(),
    ...(extra.global === true ? { global: true } : { slice: extra.slice ?? '' }),
  }
}

/** The choice for a skill. The description is read from the front matter of the edited text. */
export function skillChoiceOf(pick: Choice, original: SkillProposal, text: string): SkillChoice {
  if (pick === 'reject') return { decision: 'reject' }
  if (pick === 'edit') return { decision: 'accept', proposal: { name: original.name, description: '', text } }
  return { decision: 'accept' }
}

/** The choice for a global record, which has no slice to pick. */
export function globalRecordChoiceOf(pick: Choice, draft: ADRProposal): ADRChoice {
  if (pick === 'reject') return { decision: 'reject' }
  if (pick === 'edit') return { decision: 'accept', proposal: editedRecord(draft, { global: true }) }
  return { decision: 'accept' }
}
