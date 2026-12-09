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

  it('reads the text, the scope, the repository and the tag', () => {
    expect(parseKnowledgeFilters({ q: 'terraform', scope: 'repository', repo: 'r1', tag: 'infra' })).toEqual({
      q: 'terraform',
      scope: 'repository',
      repo: 'r1',
      tag: 'infra',
    })
  })

  it('treats a scope it does not know as unset and takes the first of a repeated value', () => {
    expect(parseKnowledgeFilters({ scope: 'everywhere', q: ['a', 'b'] })).toEqual({ ...emptyKnowledgeFilters(), q: 'a' })
  })

  it('drops the repository of the global scope', () => {
    expect(parseKnowledgeFilters({ scope: 'global', repo: 'r1' }).repo).toBe('')
  })
})

describe('toKnowledgeQuery', () => {
  it('leaves out the defaults', () => {
    expect(toKnowledgeQuery(emptyKnowledgeFilters())).toEqual({})
    expect(toKnowledgeQuery({ ...emptyKnowledgeFilters(), q: '   ' })).toEqual({})
  })

  it('writes what is set and round trips', () => {
    const filters = { q: 'review', scope: 'repository' as const, repo: 'r1', tag: 'docs' }
    expect(toKnowledgeQuery(filters)).toEqual({ q: 'review', scope: 'repository', repo: 'r1', tag: 'docs' })
    expect(parseKnowledgeFilters(toKnowledgeQuery(filters))).toEqual(filters)
  })

  it('writes no repository for the global scope', () => {
    expect(toKnowledgeQuery({ q: '', scope: 'global', repo: 'r1', tag: '' })).toEqual({ scope: 'global' })
  })
})

describe('the helpers', () => {
  it('says when a filter narrows the list', () => {
    expect(hasActiveKnowledgeFilter(emptyKnowledgeFilters())).toBe(false)
    expect(hasActiveKnowledgeFilter({ ...emptyKnowledgeFilters(), tag: 'x' })).toBe(true)
  })

  it('names the parameters of the API call', () => {
    expect(knowledgeParams({ q: ' a ', scope: 'global', repo: '', tag: 't' })).toEqual({
      q: 'a',
      scope: 'global',
      repository_id: '',
      tag: 't',
    })
  })
})
