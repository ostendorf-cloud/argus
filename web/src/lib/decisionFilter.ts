// The filters of the decisions page. They live in the URL query, like the filters of the work
// list, so a link and a reload keep them.

/**
 * The tabs of the page. Decisions is the default, so it stays out of the URL. The tab adrs
 * only points to the records, which live in the Knowledge view since they became files.
 */
export const decisionTabs = ['decisions', 'adrs', 'approvals'] as const
export type DecisionTab = (typeof decisionTabs)[number]

export interface DecisionFilters {
  tab: DecisionTab
  /** A repository id. Empty means every repository. */
  repo: string
  /** Text that the question or the answer must contain. */
  q: string
}

export function emptyDecisionFilters(): DecisionFilters {
  return { tab: 'decisions', repo: '', q: '' }
}

type QueryValue = string | null | (string | null)[] | undefined

function single(value: QueryValue): string {
  const first = Array.isArray(value) ? value[0] : value
  return typeof first === 'string' ? first : ''
}

/** Reads the filters from a route query. A value the app does not know counts as unset. */
export function parseDecisionFilters(query: Record<string, QueryValue>): DecisionFilters {
  const tab = single(query.tab)
  return {
    tab: decisionTabs.find((entry) => entry === tab) ?? 'decisions',
    repo: single(query.repo),
    q: single(query.q),
  }
}

/** The route query of the filters. A default value is left out to keep the link short. */
export function toDecisionQuery(filters: DecisionFilters): Record<string, string> {
  const query: Record<string, string> = {}
  if (filters.tab !== 'decisions') query.tab = filters.tab
  if (filters.repo) query.repo = filters.repo
  if (filters.q.trim()) query.q = filters.q
  return query
}

/** True when a filter narrows the list. The tab does not count. */
export function hasActiveDecisionFilter(filters: DecisionFilters): boolean {
  return filters.repo !== '' || filters.q.trim() !== ''
}

/** The kind the server is asked for on a tab of decisions. The tab adrs lists no decisions. */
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
