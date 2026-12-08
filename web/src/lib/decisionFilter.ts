// The filters of the decisions page. They live in the URL query, like the filters of the work
// list, so a link and a reload keep them.

/** The tabs of the page. Decisions is the default, so it stays out of the URL. */
export const decisionTabs = ['decisions', 'adrs', 'approvals'] as const
export type DecisionTab = (typeof decisionTabs)[number]

/** The scope value of the records that hold for the whole workspace. */
export const GLOBAL_SCOPE = 'global'

export const adrStatuses = ['proposed', 'accepted', 'superseded', 'rejected'] as const
export type AdrStatusFilter = (typeof adrStatuses)[number]

export interface DecisionFilters {
  tab: DecisionTab
  /** A repository id. On the ADR tab it may also be GLOBAL_SCOPE. Empty means every scope. */
  repo: string
  /** Text that the question, the answer or the record must contain. */
  q: string
  /** A status of a record. Only the ADR tab reads it. */
  status: AdrStatusFilter | ''
}

export function emptyDecisionFilters(): DecisionFilters {
  return { tab: 'decisions', repo: '', q: '', status: '' }
}

type QueryValue = string | null | (string | null)[] | undefined

function single(value: QueryValue): string {
  const first = Array.isArray(value) ? value[0] : value
  return typeof first === 'string' ? first : ''
}

/** Reads the filters from a route query. A value the app does not know counts as unset. */
export function parseDecisionFilters(query: Record<string, QueryValue>): DecisionFilters {
  const tab = single(query.tab)
  const status = single(query.status)
  const filters: DecisionFilters = {
    tab: decisionTabs.find((entry) => entry === tab) ?? 'decisions',
    repo: single(query.repo),
    q: single(query.q),
    status: adrStatuses.find((entry) => entry === status) ?? '',
  }
  // Only records have a global scope and a status.
  if (filters.tab !== 'adrs') {
    if (filters.repo === GLOBAL_SCOPE) filters.repo = ''
    filters.status = ''
  }
  return filters
}

/** The route query of the filters. A default value is left out to keep the link short. */
export function toDecisionQuery(filters: DecisionFilters): Record<string, string> {
  const query: Record<string, string> = {}
  if (filters.tab !== 'decisions') query.tab = filters.tab
  if (filters.repo) query.repo = filters.repo
  if (filters.q.trim()) query.q = filters.q
  if (filters.tab === 'adrs' && filters.status) query.status = filters.status
  return query
}

/** True when a filter narrows the list. The tab does not count. */
export function hasActiveDecisionFilter(filters: DecisionFilters): boolean {
  return filters.repo !== '' || filters.q.trim() !== '' || filters.status !== ''
}

/** The kind the server is asked for on a tab of decisions. The ADR tab lists records. */
export function kindOfTab(tab: DecisionTab): 'decision' | 'routine' | null {
  switch (tab) {
    case 'decisions':
      return 'decision'
    case 'approvals':
      return 'routine'
    default:
      return null
  }
}
