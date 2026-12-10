import { describe, expect, it } from 'vitest'
import type { WorkItem } from '../api/types'
import { applyFilters, emptyFilters, hasActiveFilter, parseFilters, patchFilters, toQuery } from './workFilter'

describe('patchFilters', () => {
  it('turns "all" on for a finished state', () => {
    for (const state of ['done', 'cancelled'] as const) {
      expect(patchFilters(emptyFilters(), { state })).toMatchObject({ state, all: true })
    }
    expect(patchFilters(emptyFilters(), { state: 'running' })).toMatchObject({ state: 'running', all: false })
  })

  it('drops a finished state when the user picks "open"', () => {
    const current = { ...emptyFilters(), state: 'done' as const, all: true }
    expect(patchFilters(current, { all: false })).toMatchObject({ state: '', all: false })
    const cancelled = { ...emptyFilters(), state: 'cancelled' as const, all: true, repo: 'r1' }
    expect(patchFilters(cancelled, { all: false })).toMatchObject({ state: '', all: false, repo: 'r1' })
  })

  it('keeps a state of the open list when the user picks "open"', () => {
    const current = { ...emptyFilters(), state: 'running' as const, all: true }
    expect(patchFilters(current, { all: false })).toMatchObject({ state: 'running', all: false })
  })

  it('keeps "all" for a finished state when the user picks "all"', () => {
    const current = { ...emptyFilters(), state: 'done' as const, all: true }
    expect(patchFilters(current, { all: true })).toMatchObject({ state: 'done', all: true })
  })
})

function item(id: string, fields: Partial<WorkItem> = {}): WorkItem {
  return {
    id,
    repository_id: 'r1',
    title: `Title ${id}`,
    phase: 'ready',
    commit_type: 'feat',
    parent_id: '',
    created_at: '2026-12-01T00:00:00Z',
    ...fields,
  } as WorkItem
}

const list = [
  item('a', { title: 'Send a web push', phase: 'running', created_at: '2026-12-05T00:00:00Z' }),
  item('b', { repository_id: 'r2', phase: 'waiting_owner', commit_type: 'fix', created_at: '2026-12-04T00:00:00Z' }),
  item('c', { title: 'Slice of a', parent_id: 'a', phase: 'done', created_at: '2026-12-03T00:00:00Z' }),
  item('d', { repository_id: 'r2', phase: 'cancelled', commit_type: '', created_at: '2026-12-02T00:00:00Z' }),
]

const ids = (items: WorkItem[]): string[] => items.map((entry) => entry.id)

describe('applyFilters', () => {
  it('keeps every item and the order without a filter', () => {
    expect(ids(applyFilters(list, emptyFilters()))).toEqual(['a', 'b', 'c', 'd'])
  })

  it('filters by repository', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), repo: 'r2' }))).toEqual(['b', 'd'])
  })

  it('filters by state group', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), state: 'needs_me' }))).toEqual(['b'])
    expect(ids(applyFilters(list, { ...emptyFilters(), state: 'running' }))).toEqual(['a'])
    expect(ids(applyFilters(list, { ...emptyFilters(), state: 'done' }))).toEqual(['c'])
  })

  it('counts a done item with open proposals as needing the owner', () => {
    const withProposals = [...list, item('e', { phase: 'done', open_proposals: 2, created_at: '2026-12-01T00:00:00Z' })]
    expect(ids(applyFilters(withProposals, { ...emptyFilters(), state: 'needs_me' }))).toEqual(['b', 'e'])
    // It is still done.
    expect(ids(applyFilters(withProposals, { ...emptyFilters(), state: 'done' }))).toEqual(['c', 'e'])
    expect(ids(applyFilters(withProposals, { ...emptyFilters(), sort: 'needs_me' }))).toEqual(['b', 'e', 'a', 'c', 'd'])
  })

  it('filters by type', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), type: 'fix' }))).toEqual(['b'])
  })

  it('searches the title without regard to case or outer spaces', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), q: '  WEB PUSH ' }))).toEqual(['a'])
  })

  it('hides slices on request', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), top: true }))).toEqual(['a', 'b', 'd'])
  })

  it('combines the filters', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), repo: 'r2', state: 'cancelled' }))).toEqual(['d'])
    expect(applyFilters(list, { ...emptyFilters(), repo: 'r1', type: 'fix' })).toEqual([])
  })

  it('sorts oldest first and needs me first without changing the input', () => {
    expect(ids(applyFilters(list, { ...emptyFilters(), sort: 'oldest' }))).toEqual(['d', 'c', 'b', 'a'])
    expect(ids(applyFilters(list, { ...emptyFilters(), sort: 'needs_me' }))).toEqual(['b', 'a', 'c', 'd'])
    expect(ids(list)).toEqual(['a', 'b', 'c', 'd'])
  })
})

describe('the filters in the query', () => {
  it('round trips', () => {
    const filters = { ...emptyFilters(), repo: 'r2', state: 'waiting' as const, type: 'fix', q: 'push', top: true, sort: 'oldest' as const }
    expect(parseFilters(toQuery(filters))).toEqual(filters)
  })

  it('leaves defaults out', () => {
    expect(toQuery(emptyFilters())).toEqual({})
    expect(toQuery({ ...emptyFilters(), q: '   ' })).toEqual({})
  })

  it('ignores unknown values and takes the first of a repeated key', () => {
    const filters = parseFilters({ state: 'nonsense', sort: 'random', repo: ['r1', 'r2'], top: '0' })
    expect(filters).toEqual({ ...emptyFilters(), repo: 'r1' })
  })

  it('needs the full list for the finished states', () => {
    expect(parseFilters({ state: 'done' }).all).toBe(true)
    expect(parseFilters({ state: 'cancelled' }).all).toBe(true)
    expect(parseFilters({ state: 'running' }).all).toBe(false)
  })

  it('counts narrowing filters as active, not the sort or the full list', () => {
    expect(hasActiveFilter(emptyFilters())).toBe(false)
    expect(hasActiveFilter({ ...emptyFilters(), all: true, sort: 'oldest' })).toBe(false)
    expect(hasActiveFilter({ ...emptyFilters(), q: 'x' })).toBe(true)
    expect(hasActiveFilter({ ...emptyFilters(), top: true })).toBe(true)
  })
})
