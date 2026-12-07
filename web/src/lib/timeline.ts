import type { AuditEntry, Run } from '../api/types'

export type TimelineEntry =
  | { kind: 'run'; at: string; key: string; run: Run }
  | { kind: 'audit'; at: string; key: string; audit: AuditEntry }

function time(iso: string): number {
  const ms = new Date(iso).getTime()
  return Number.isNaN(ms) ? 0 : ms
}

/**
 * Merges runs and audit entries into one list, newest first. A run sits at its start time.
 * At the same instant the audit entry counts as earlier, because the scheduler decides
 * first and the run follows.
 */
export function mergeTimeline(
  runs: Run[] | null | undefined,
  audit: AuditEntry[] | null | undefined,
): TimelineEntry[] {
  const entries: TimelineEntry[] = []
  ;(audit ?? []).forEach((entry, index) => {
    entries.push({ kind: 'audit', at: entry.at, key: `audit-${index}-${entry.at}`, audit: entry })
  })
  for (const run of runs ?? []) {
    entries.push({ kind: 'run', at: run.started_at, key: `run-${run.id}`, run })
  }
  const rank = (entry: TimelineEntry): number => (entry.kind === 'audit' ? 0 : 1)
  return entries
    .map((entry, index) => ({ entry, index }))
    .sort(
      (a, b) =>
        time(b.entry.at) - time(a.entry.at) ||
        rank(b.entry) - rank(a.entry) ||
        b.index - a.index,
    )
    .map(({ entry }) => entry)
}
