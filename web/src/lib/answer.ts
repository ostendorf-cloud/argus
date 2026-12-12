import type { MessageKey } from '../i18n'

/**
 * What the owner chose on a card. A key of the server stands for itself, "answer" is a free
 * text, and the quick "Continue" is "continue". The status line after the answer follows from it.
 */
export type AnswerKind = 'answer' | 'continue' | 'cancel' | 'done' | 'recheck' | 'rewrote' | 'resign' | 'drop'

const sentTexts: Record<AnswerKind, MessageKey> = {
  answer: 'inbox.sent',
  continue: 'inbox.sent',
  cancel: 'inbox.cancelled',
  done: 'inbox.sentDone',
  recheck: 'inbox.sentRetry',
  rewrote: 'inbox.sentRetry',
  resign: 'inbox.sentResign',
  drop: 'inbox.sentDrop',
}

/** The status line for the answer the owner chose. */
export function sentKey(kind: AnswerKind): MessageKey {
  return sentTexts[kind]
}

/** The kind of an option of a card. An option without a known key counts as a free answer. */
export function kindOf(key: string | undefined): AnswerKind {
  return key !== undefined && Object.hasOwn(sentTexts, key) ? (key as AnswerKind) : 'answer'
}
