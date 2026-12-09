// The filters of the Knowledge view. They live in the URL query, like the filters of the work
// list, so a link and a reload keep them. The server does the searching and the filtering.

/**
 * The scopes of a skill: the configuration repository (global), the configuration repository for
 * one repository of other people (owner), or a skill the repository carries itself (repository).
 */
export const knowledgeScopes = ['global', 'owner', 'repository'] as const
export type KnowledgeScope = (typeof knowledgeScopes)[number]

/** What the list holds: skills, decision records, or both when no kind is chosen. */
export const knowledgeKinds = ['skill', 'decision'] as const
export type KnowledgeKind = (typeof knowledgeKinds)[number]

export interface KnowledgeFilters {
  /** Text to search for. The server matches the start of words. */
  q: string
  /** Empty means both kinds. */
  kind: KnowledgeKind | ''
  /** Empty means both scopes. */
  scope: KnowledgeScope | ''
  /** A repository id. Empty means every repository. A global entry has none. */
  repo: string
  /** A tag of a skill. Empty means every tag. A record has none. */
  tag: string
}

export function emptyKnowledgeFilters(): KnowledgeFilters {
  return { q: '', kind: '', scope: '', repo: '', tag: '' }
}

type QueryValue = string | null | (string | null)[] | undefined

function single(value: QueryValue): string {
  const first = Array.isArray(value) ? value[0] : value
  return typeof first === 'string' ? first : ''
}

/** Reads the filters from a route query. A value the app does not know counts as unset. */
export function parseKnowledgeFilters(query: Record<string, QueryValue>): KnowledgeFilters {
  const scope = single(query.scope)
  const kind = single(query.kind)
  const filters: KnowledgeFilters = {
    q: single(query.q),
    kind: knowledgeKinds.find((entry) => entry === kind) ?? '',
    scope: knowledgeScopes.find((entry) => entry === scope) ?? '',
    repo: single(query.repo),
    tag: single(query.tag),
  }
  // A global entry and an owner entry have no repository id.
  if (filters.scope === 'global' || filters.scope === 'owner') filters.repo = ''
  // A tag belongs to a skill.
  if (filters.kind === 'decision') filters.tag = ''
  return filters
}

/** The route query of the filters. A default value is left out to keep the link short. */
export function toKnowledgeQuery(filters: KnowledgeFilters): Record<string, string> {
  const query: Record<string, string> = {}
  if (filters.q.trim()) query.q = filters.q
  if (filters.kind) query.kind = filters.kind
  if (filters.scope) query.scope = filters.scope
  if (filters.repo && filters.scope !== 'global' && filters.scope !== 'owner') query.repo = filters.repo
  if (filters.tag && filters.kind !== 'decision') query.tag = filters.tag
  return query
}

/** True when a filter narrows the list. */
export function hasActiveKnowledgeFilter(filters: KnowledgeFilters): boolean {
  return (
    filters.q.trim() !== '' || filters.kind !== '' || filters.scope !== '' || filters.repo !== '' || filters.tag !== ''
  )
}

/** The parameters of the API call. */
export function knowledgeParams(filters: KnowledgeFilters): {
  q: string
  kind: string
  scope: string
  repository_id: string
  tag: string
} {
  return { q: filters.q.trim(), kind: filters.kind, scope: filters.scope, repository_id: filters.repo, tag: filters.tag }
}
