import { describe, expect, it } from 'vitest'
import {
  emptyKnowledgeFilters,
  hasActiveKnowledgeFilter,
  knowledgeParams,
  parseKnowledgeFilters,
  toKnowledgeQuery,
} from './knowledgeFilter'

describe('parseKnowledgeFilters', () => {
  it('has no filter without a query', () => {
    expect(parseKnowledgeFilters({})).toEqual(emptyKnowledgeFilters())
  })

  it('reads the text, the kind, the scope, the repository and the tag', () => {
    expect(parseKnowledgeFilters({ q: 'terraform', kind: 'skill', scope: 'repository', repo: 'r1', tag: 'infra' })).toEqual({
      q: 'terraform',
      kind: 'skill',
      scope: 'repository',
      repo: 'r1',
      tag: 'infra',
    })
  })

  it('treats a scope or a kind it does not know as unset and takes the first of a repeated value', () => {
    expect(parseKnowledgeFilters({ scope: 'everywhere', kind: 'concept', q: ['a', 'b'] })).toEqual({
      ...emptyKnowledgeFilters(),
      q: 'a',
    })
  })

  it('drops the repository of the global scope and the tag of the records', () => {
    expect(parseKnowledgeFilters({ scope: 'global', repo: 'r1' }).repo).toBe('')
    expect(parseKnowledgeFilters({ kind: 'decision', tag: 'docs' }).tag).toBe('')
  })

  it('knows the owner scope and drops its repository id', () => {
    expect(parseKnowledgeFilters({ scope: 'owner', repo: 'r1' })).toEqual({ ...emptyKnowledgeFilters(), scope: 'owner' })
    expect(toKnowledgeQuery({ q: '', kind: '', scope: 'owner', repo: 'r1', tag: '' })).toEqual({ scope: 'owner' })
  })
})

describe('toKnowledgeQuery', () => {
  it('leaves out the defaults', () => {
    expect(toKnowledgeQuery(emptyKnowledgeFilters())).toEqual({})
    expect(toKnowledgeQuery({ ...emptyKnowledgeFilters(), q: '   ' })).toEqual({})
  })

  it('writes what is set and round trips', () => {
    const filters = { q: 'review', kind: 'skill' as const, scope: 'repository' as const, repo: 'r1', tag: 'docs' }
    expect(toKnowledgeQuery(filters)).toEqual({ q: 'review', kind: 'skill', scope: 'repository', repo: 'r1', tag: 'docs' })
    expect(parseKnowledgeFilters(toKnowledgeQuery(filters))).toEqual(filters)
  })

  it('writes no repository for the global scope and no tag for the records', () => {
    expect(toKnowledgeQuery({ q: '', kind: '', scope: 'global', repo: 'r1', tag: '' })).toEqual({ scope: 'global' })
    expect(toKnowledgeQuery({ q: '', kind: 'decision', scope: '', repo: '', tag: 'docs' })).toEqual({ kind: 'decision' })
  })
})

describe('the helpers', () => {
  it('says when a filter narrows the list', () => {
    expect(hasActiveKnowledgeFilter(emptyKnowledgeFilters())).toBe(false)
    expect(hasActiveKnowledgeFilter({ ...emptyKnowledgeFilters(), tag: 'x' })).toBe(true)
    expect(hasActiveKnowledgeFilter({ ...emptyKnowledgeFilters(), kind: 'decision' })).toBe(true)
  })

  it('names the parameters of the API call', () => {
    expect(knowledgeParams({ q: ' a ', kind: 'decision', scope: 'global', repo: '', tag: 't' })).toEqual({
      q: 'a',
      kind: 'decision',
      scope: 'global',
      repository_id: '',
      tag: 't',
    })
  })
})
