import { describe, expect, it } from 'vitest'
import { branchName, commitTypes, isCommitType, slugify, validSlug } from './branch'

describe('slugify', () => {
  // The same cases as the Go test of the server, so both sides derive the same slug.
  it.each([
    ['Add a named sum', 'add-a-named-sum'],
    ['  Fix: the  CI   cache! ', 'fix-the-ci-cache'],
    ['Prüfung der Größe', 'pruefung-der-groesse'],
    ['v2.0 release notes', 'v2-0-release-notes'],
    ['---', ''],
    ['ab', ''],
    ['日本語', ''],
    ['a'.repeat(80), 'a'.repeat(50)],
    ['Add ' + 'long '.repeat(20), 'add-long-long-long-long-long-long-long-long-long'],
  ])('turns %j into %j', (title, slug) => {
    expect(slugify(title)).toBe(slug)
    if (slug !== '') expect(validSlug(slug)).toBe(true)
  })
})

describe('validSlug', () => {
  it.each([
    ['add-it', true],
    ['abc', true],
    ['a'.repeat(50), true],
    ['a'.repeat(51), false],
    ['ab', false],
    ['-abc', false],
    ['abc-', false],
    ['a--b', false],
    ['Abc', false],
    ['a_b', false],
    ['a/b', false],
    ['a b', false],
    ['', false],
  ])('%j is %s', (slug, ok) => {
    expect(validSlug(slug)).toBe(ok)
  })
})

describe('commit types', () => {
  it('lists the types of the server', () => {
    expect([...commitTypes]).toEqual(['feat', 'fix', 'docs', 'refactor', 'test', 'chore', 'ci', 'build', 'perf', 'style'])
    expect(isCommitType('fix')).toBe(true)
    expect(isCommitType('feature')).toBe(false)
    expect(isCommitType('Fix')).toBe(false)
    expect(branchName('fix', 'the-cache')).toBe('fix/the-cache')
  })
})
