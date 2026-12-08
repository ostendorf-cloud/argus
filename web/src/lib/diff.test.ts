import { describe, expect, it } from 'vitest'
import { diffLines, diffStats, foldDiff, type DiffLine } from './diff'

const show = (lines: DiffLine[]): string[] =>
  lines.map((line) => `${line.kind === 'added' ? '+' : line.kind === 'removed' ? '-' : ' '}${line.text}`)

describe('diffLines', () => {
  it('marks nothing for the same text', () => {
    expect(show(diffLines('a\nb\n', 'a\nb\n'))).toEqual([' a', ' b'])
    expect(diffLines('', '')).toEqual([])
  })

  it('marks added lines in the middle and at the end', () => {
    expect(show(diffLines('a\nc\n', 'a\nb\nc\nd\n'))).toEqual([' a', '+b', ' c', '+d'])
  })

  it('marks removed lines in place', () => {
    expect(show(diffLines('a\nb\nc\n', 'a\nc\n'))).toEqual([' a', '-b', ' c'])
  })

  it('shows a changed line as removed and added', () => {
    expect(show(diffLines('a\nold\nc\n', 'a\nnew\nc\n'))).toEqual([' a', '-old', '+new', ' c'])
  })

  it('handles a new document and an emptied one', () => {
    expect(show(diffLines('', 'a\nb\n'))).toEqual(['+a', '+b'])
    expect(show(diffLines('a\nb\n', ''))).toEqual(['-a', '-b'])
  })

  it('keeps repeated lines apart', () => {
    expect(show(diffLines('x\ny\nx\n', 'x\nx\ny\nx\n'))).toEqual([' x', '+x', ' y', ' x'])
  })

  it('does not count a final newline as a line', () => {
    expect(show(diffLines('a', 'a\n'))).toEqual([' a'])
    expect(show(diffLines('a\n\nb\n', 'a\nb\n'))).toEqual([' a', '-', ' b'])
  })

  it('reports the lines of both sides in the result', () => {
    const before = ['one', 'two', 'three', 'four', 'five'].join('\n')
    const after = ['one', 'three', 'four', 'extra', 'five', 'six'].join('\n')
    const lines = diffLines(before, after)
    expect(lines.filter((line) => line.kind !== 'added').map((line) => line.text)).toEqual(before.split('\n'))
    expect(lines.filter((line) => line.kind !== 'removed').map((line) => line.text)).toEqual(after.split('\n'))
    expect(diffStats(lines)).toEqual({ added: 2, removed: 1 })
  })

  it('replaces a very large middle instead of building a huge table', () => {
    const before = Array.from({ length: 3000 }, (_, i) => `a${i}`).join('\n')
    const after = Array.from({ length: 3000 }, (_, i) => `b${i}`).join('\n')
    expect(diffStats(diffLines(before, after))).toEqual({ added: 3000, removed: 3000 })
  })
})

describe('foldDiff', () => {
  it('keeps the context around a change and folds the rest', () => {
    const before = Array.from({ length: 20 }, (_, i) => `line ${i}`).join('\n')
    const after = before.replace('line 10', 'changed')
    const rows = foldDiff(diffLines(before, after), 2)
    expect(rows[0]).toEqual({ kind: 'gap', count: 8 })
    expect(rows.filter((row) => row.kind === 'removed' || row.kind === 'added')).toHaveLength(2)
    expect(rows[rows.length - 1]).toEqual({ kind: 'gap', count: 7 })
  })

  it('has no gap when everything is close to a change', () => {
    const rows = foldDiff(diffLines('a\nb\nc\n', 'a\nx\nc\n'))
    expect(rows.some((row) => row.kind === 'gap')).toBe(false)
  })

  it('folds an unchanged document into one gap', () => {
    expect(foldDiff(diffLines('a\nb\n', 'a\nb\n'))).toEqual([{ kind: 'gap', count: 2 }])
  })
})
