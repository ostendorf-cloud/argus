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
  const ok = { title: 'T', context: 'C', decision: 'D', consequences: 'Q' }

  it('accepts a title and the three texts', () => {
    expect(proposalProblem(ok)).toBeNull()
  })

  it('names the first problem', () => {
    expect(proposalProblem({ ...ok, title: ' ' })).toBe('title')
    expect(proposalProblem({ ...ok, title: 'x'.repeat(MAX_ADR_TITLE + 1) })).toBe('title')
    expect(proposalProblem({ ...ok, context: '' })).toBe('context')
    expect(proposalProblem({ ...ok, decision: '' })).toBe('decision')
    expect(proposalProblem({ ...ok, consequences: ' ' })).toBe('consequences')
    expect(proposalProblem({ ...ok, context: 'x'.repeat(MAX_ADR_TEXT + 1) })).toBe('long')
  })

  it('refuses a line that is a heading of the record format', () => {
    expect(proposalProblem({ ...ok, context: 'text\n## Decision Outcome\nmore' })).toBe('heading')
    expect(proposalProblem({ ...ok, consequences: '### Consequences  ' })).toBe('heading')
    expect(proposalProblem({ ...ok, decision: 'a ## Decision Outcome inside a line' })).toBeNull()
  })
})
