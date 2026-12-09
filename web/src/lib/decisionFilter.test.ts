import { describe, expect, it } from 'vitest'
import {
  emptyDecisionFilters,
  hasActiveDecisionFilter,
  kindOfTab,
  parseDecisionFilters,
  toDecisionQuery,
} from './decisionFilter'

describe('parseDecisionFilters', () => {
  it('defaults to the decisions tab without a filter', () => {
    expect(parseDecisionFilters({})).toEqual(emptyDecisionFilters())
  })

  it('reads the tab, the repository and the text', () => {
    expect(parseDecisionFilters({ tab: 'approvals', repo: 'r1', q: 'queue' })).toEqual({
      tab: 'approvals',
      repo: 'r1',
      q: 'queue',
    })
  })

  it('keeps the tab of the records, which points to the Knowledge view', () => {
    expect(parseDecisionFilters({ tab: 'adrs' }).tab).toBe('adrs')
  })

  it('treats a value it does not know as unset', () => {
    expect(parseDecisionFilters({ tab: 'x' })).toEqual(emptyDecisionFilters())
  })

  it('takes the first of a repeated value', () => {
    expect(parseDecisionFilters({ q: ['a', 'b'] }).q).toBe('a')
  })
})

describe('toDecisionQuery', () => {
  it('leaves out the defaults', () => {
    expect(toDecisionQuery(emptyDecisionFilters())).toEqual({})
    expect(toDecisionQuery({ ...emptyDecisionFilters(), q: '   ' })).toEqual({})
  })

  it('writes what is set', () => {
    expect(toDecisionQuery({ tab: 'approvals', repo: 'r1', q: 'x' })).toEqual({ tab: 'approvals', repo: 'r1', q: 'x' })
    expect(toDecisionQuery({ tab: 'adrs', repo: '', q: '' })).toEqual({ tab: 'adrs' })
  })

  it('round trips', () => {
    const filters = { tab: 'approvals', repo: 'r1', q: 'a b' } as const
    expect(parseDecisionFilters(toDecisionQuery(filters))).toEqual(filters)
  })
})

describe('hasActiveDecisionFilter and kindOfTab', () => {
  it('does not count the tab', () => {
    expect(hasActiveDecisionFilter({ ...emptyDecisionFilters(), tab: 'adrs' })).toBe(false)
    expect(hasActiveDecisionFilter({ ...emptyDecisionFilters(), q: 'x' })).toBe(true)
    expect(hasActiveDecisionFilter({ ...emptyDecisionFilters(), repo: 'r' })).toBe(true)
  })

  it('maps a tab to the kind the server is asked for', () => {
    expect(kindOfTab('decisions')).toBe('decision')
    expect(kindOfTab('approvals')).toBe('routine')
    expect(kindOfTab('adrs')).toBeNull()
  })
})
