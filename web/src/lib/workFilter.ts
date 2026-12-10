import type { WorkItem } from '../api/types'
import { stateGroup, type StateGroup } from './status'

/** The order choices of the list. The server sends the newest first. */
export const sortKeys = ['newest', 'oldest', 'needs_me'] as const
export type SortKey = (typeof sortKeys)[number]

export interface WorkFilters {
  /** A repository id. Empty means every repository. */
  repo: string
  /** A state group. Empty means every state. */
  state: StateGroup | ''
  /** A Conventional Commits type. Empty means every type. */
  type: string
  /** Text that the title must contain. Case does not matter. */
  q: string
  /** True shows only top level items. */
  top: boolean
  /** True includes done and cancelled items. */
  all: boolean
  sort: SortKey
}

export const stateGroups: readonly StateGroup[] = ['needs_me', 'running', 'waiting', 'done', 'cancelled']

export function emptyFilters(): WorkFilters {
  return { repo: '', state: '', type: '', q: '', top: false, all: false, sort: 'newest' }
}

type QueryValue = string | null | (string | null)[] | undefined

function single(value: QueryValue): string {
  const first = Array.isArray(value) ? value[0] : value
  return typeof first === 'string' ? first : ''
}

/** Reads the filters from a route query. A value the app does not know counts as unset. */
export function parseFilters(query: Record<string, QueryValue>): WorkFilters {
  const state = single(query.state)
  const sort = single(query.sort)
  const filters: WorkFilters = {
    repo: single(query.repo),
    state: stateGroups.find((group) => group === state) ?? '',
    type: single(query.type),
    q: single(query.q),
    top: single(query.top) === '1',
    all: single(query.all) === '1',
    sort: sortKeys.find((key) => key === sort) ?? 'newest',
  }
  // The finished items are only in the list when it is loaded in full.
  if (filters.state === 'done' || filters.state === 'cancelled') filters.all = true
  return filters
}

/**
 * The filters after a change. The state "done" or "cancelled" needs the full list, so choosing
 * it turns "all" on. Choosing "open" while such a state is set drops the state: nothing
 * finished is in the open list, and the click must not be undone by the state.
 */
export function patchFilters(current: WorkFilters, patch: Partial<WorkFilters>): WorkFilters {
  const next = { ...current, ...patch }
  const finished = next.state === 'done' || next.state === 'cancelled'
  if (finished && patch.all === false) next.state = ''
  else if (finished) next.all = true
  return next
}

/** The route query of the filters. A default value is left out to keep the link short. */
export function toQuery(filters: WorkFilters): Record<string, string> {
  const query: Record<string, string> = {}
  if (filters.repo) query.repo = filters.repo
  if (filters.state) query.state = filters.state
  if (filters.type) query.type = filters.type
  if (filters.q.trim()) query.q = filters.q
  if (filters.top) query.top = '1'
  if (filters.all) query.all = '1'
  if (filters.sort !== 'newest') query.sort = filters.sort
  return query
}

/** True when a filter narrows the list. The sort order and the open or all choice do not count. */
export function hasActiveFilter(filters: WorkFilters): boolean {
  return filters.repo !== '' || filters.state !== '' || filters.type !== '' || filters.q.trim() !== '' || filters.top
}

/** Filters and orders the list. The input list is not changed. */
export function applyFilters(items: readonly WorkItem[], filters: WorkFilters): WorkItem[] {
  const needle = filters.q.trim().toLowerCase()
  const shown = items.filter((item) => {
    if (filters.repo && item.repository_id !== filters.repo) return false
    if (filters.state && !inGroup(item, filters.state)) return false
    if (filters.type && item.commit_type !== filters.type) return false
    if (needle && !item.title.toLowerCase().includes(needle)) return false
    if (filters.top && item.parent_id) return false
    return true
  })
  switch (filters.sort) {
    case 'oldest':
      return shown.sort((a, b) => a.created_at.localeCompare(b.created_at))
    case 'needs_me':
      // The sort is stable, so the order of the server stays inside each group.
      return shown.sort((a, b) => rank(a) - rank(b))
    default:
      return shown
  }
}

/** True for a done item whose learning proposals wait for the owner. It is still done. */
export function hasOpenProposals(item: Pick<WorkItem, 'open_proposals'>): boolean {
  return (item.open_proposals ?? 0) > 0
}

/** An item is in the group of its phase. An item with open proposals is in "needs me" as well. */
function inGroup(item: WorkItem, group: StateGroup): boolean {
  return stateGroup(item.phase) === group || (group === 'needs_me' && hasOpenProposals(item))
}

function rank(item: WorkItem): number {
  return inGroup(item, 'needs_me') ? 0 : 1
}
