import { describe, expect, it } from 'vitest'
import { adrNumber, adrTone, draftFromDecision, MAX_ADR_TEXT, MAX_ADR_TITLE, proposalProblem, titleOf } from './adr'

describe('adrNumber', () => {
  it('pads to four digits', () => {
    expect(adrNumber(1)).toBe('ADR-0001')
    expect(adrNumber(123)).toBe('ADR-0123')
    expect(adrNumber(12345)).toBe('ADR-12345')
  })
})

describe('adrTone', () => {
  it('marks accepted good and proposed as waiting', () => {
    expect(adrTone('accepted')).toBe('good')
    expect(adrTone('proposed')).toBe('warn')
    expect(adrTone('superseded')).toBe('neutral')
    expect(adrTone('rejected')).toBe('neutral')
  })
})

describe('titleOf', () => {
  it('takes the first line that is not blank', () => {
    expect(titleOf('\n  Which database?  \nMore text')).toBe('Which database?')
  })

  it('cuts a long line at a word within the limit', () => {
    const title = titleOf(`${'word '.repeat(60)}end`)
    expect(title.length).toBeLessThanOrEqual(MAX_ADR_TITLE)
    expect(title.endsWith('...')).toBe(true)
  })
})

describe('draftFromDecision', () => {
  it('turns the question into title and context and the answer into the decision', () => {
    expect(draftFromDecision({ question: 'raw', answer: ' Use PostgreSQL. ' }, 'Which database?\nWhy?')).toEqual({
      title: 'Which database?',
      context: 'Which database?\nWhy?',
      decision: 'Use PostgreSQL.',
      consequences: '',
    })
  })

  it('falls back to the stored question', () => {
    expect(draftFromDecision({ question: 'Stored?', answer: 'Yes' }, '').title).toBe('Stored?')
  })
})

describe('proposalProblem', () => {
  const ok = { title: 'T', context: '', decision: 'D', consequences: '' }

  it('accepts a title and a decision', () => {
    expect(proposalProblem(ok)).toBeNull()
  })

  it('names the first problem', () => {
    expect(proposalProblem({ ...ok, title: ' ' })).toBe('title')
    expect(proposalProblem({ ...ok, title: 'x'.repeat(MAX_ADR_TITLE + 1) })).toBe('title')
    expect(proposalProblem({ ...ok, decision: '' })).toBe('decision')
    expect(proposalProblem({ ...ok, context: 'x'.repeat(MAX_ADR_TEXT + 1) })).toBe('long')
  })
})
