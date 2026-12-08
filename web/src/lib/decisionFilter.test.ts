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

  it('reads the tab, the repository, the text and the status of a record', () => {
    expect(parseDecisionFilters({ tab: 'adrs', repo: 'r1', q: 'queue', status: 'accepted' })).toEqual({
      tab: 'adrs',
      repo: 'r1',
      q: 'queue',
      status: 'accepted',
    })
  })

  it('treats a value it does not know as unset', () => {
    expect(parseDecisionFilters({ tab: 'x', status: 'old' })).toEqual(emptyDecisionFilters())
  })

  it('takes the first of a repeated value', () => {
    expect(parseDecisionFilters({ q: ['a', 'b'] }).q).toBe('a')
  })

  it('keeps the global scope and the status on the ADR tab only', () => {
    expect(parseDecisionFilters({ tab: 'adrs', repo: 'global', status: 'proposed' })).toMatchObject({
      repo: 'global',
      status: 'proposed',
    })
    expect(parseDecisionFilters({ tab: 'approvals', repo: 'global', status: 'proposed' })).toMatchObject({
      repo: '',
      status: '',
    })
    expect(parseDecisionFilters({ repo: 'global' }).repo).toBe('')
  })
})

describe('toDecisionQuery', () => {
  it('leaves out the defaults', () => {
    expect(toDecisionQuery(emptyDecisionFilters())).toEqual({})
    expect(toDecisionQuery({ ...emptyDecisionFilters(), q: '   ' })).toEqual({})
  })

  it('writes what is set', () => {
    expect(toDecisionQuery({ tab: 'adrs', repo: 'global', q: 'x', status: 'accepted' })).toEqual({
      tab: 'adrs',
      repo: 'global',
      q: 'x',
      status: 'accepted',
    })
    expect(toDecisionQuery({ tab: 'approvals', repo: 'r1', q: '', status: 'accepted' })).toEqual({
      tab: 'approvals',
      repo: 'r1',
    })
  })

  it('round trips', () => {
    const filters = { tab: 'adrs', repo: 'r1', q: 'a b', status: 'rejected' } as const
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
