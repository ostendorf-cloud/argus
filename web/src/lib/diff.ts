// A small line based diff for the concept change at the plan gate. It has no dependency:
// the common start and end are cut off, and a longest common subsequence of the middle
// decides what stays.

export type DiffKind = 'same' | 'added' | 'removed'

export interface DiffLine {
  kind: DiffKind
  text: string
}

/** The largest table of the longest common subsequence. A bigger middle counts as replaced. */
const MAX_CELLS = 4_000_000

function splitLines(text: string): string[] {
  if (text === '') return []
  const lines = text.split('\n')
  // A final newline ends the last line. It does not start an empty one.
  if (lines[lines.length - 1] === '') lines.pop()
  return lines
}

/** The lines of `after` against `before`, in the order of `after`, removed lines in place. */
export function diffLines(before: string, after: string): DiffLine[] {
  const a = splitLines(before)
  const b = splitLines(after)

  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let endA = a.length
  let endB = b.length
  while (endA > start && endB > start && a[endA - 1] === b[endB - 1]) {
    endA--
    endB--
  }

  const out: DiffLine[] = a.slice(0, start).map((text) => ({ kind: 'same', text }))
  out.push(...middle(a.slice(start, endA), b.slice(start, endB)))
  out.push(...a.slice(endA).map((text): DiffLine => ({ kind: 'same', text })))
  return out
}

function middle(a: string[], b: string[]): DiffLine[] {
  if (a.length === 0) return b.map((text) => ({ kind: 'added', text }))
  if (b.length === 0) return a.map((text) => ({ kind: 'removed', text }))
  if ((a.length + 1) * (b.length + 1) > MAX_CELLS) {
    return [
      ...a.map((text): DiffLine => ({ kind: 'removed', text })),
      ...b.map((text): DiffLine => ({ kind: 'added', text })),
    ]
  }

  // lcs[i][j] is the length of the common subsequence of a[i..] and b[j..].
  const width = b.length + 1
  const lcs = new Uint32Array((a.length + 1) * width)
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      lcs[i * width + j] =
        a[i] === b[j]
          ? (lcs[(i + 1) * width + j + 1] ?? 0) + 1
          : Math.max(lcs[(i + 1) * width + j] ?? 0, lcs[i * width + j + 1] ?? 0)
    }
  }

  const out: DiffLine[] = []
  let i = 0
  let j = 0
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) {
      out.push({ kind: 'same', text: a[i] as string })
      i++
      j++
    } else if ((lcs[(i + 1) * width + j] ?? 0) >= (lcs[i * width + j + 1] ?? 0)) {
      out.push({ kind: 'removed', text: a[i] as string })
      i++
    } else {
      out.push({ kind: 'added', text: b[j] as string })
      j++
    }
  }
  for (; i < a.length; i++) out.push({ kind: 'removed', text: a[i] as string })
  for (; j < b.length; j++) out.push({ kind: 'added', text: b[j] as string })
  return out
}

/** A row of the shortened view: a line, or a run of unchanged lines that is left out. */
export type DiffRow = DiffLine | { kind: 'gap'; count: number }

/** Keeps `context` unchanged lines around each change and folds the rest into gaps. */
export function foldDiff(lines: DiffLine[], context = 3): DiffRow[] {
  const keep = new Array<boolean>(lines.length).fill(false)
  lines.forEach((line, index) => {
    if (line.kind === 'same') return
    for (let k = Math.max(0, index - context); k <= Math.min(lines.length - 1, index + context); k++) keep[k] = true
  })
  const rows: DiffRow[] = []
  let gap = 0
  lines.forEach((line, index) => {
    if (keep[index]) {
      if (gap > 0) rows.push({ kind: 'gap', count: gap })
      gap = 0
      rows.push(line)
    } else {
      gap++
    }
  })
  if (gap > 0) rows.push({ kind: 'gap', count: gap })
  return rows
}

/** How many lines were added and removed. */
export function diffStats(lines: DiffLine[]): { added: number; removed: number } {
  let added = 0
  let removed = 0
  for (const line of lines) {
    if (line.kind === 'added') added++
    else if (line.kind === 'removed') removed++
  }
  return { added, removed }
}
