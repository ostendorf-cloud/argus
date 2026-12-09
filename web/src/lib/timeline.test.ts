import { describe, expect, it } from 'vitest'
import type { AuditEntry, Run } from '../api/types'
import { mergeTimeline } from './timeline'

function run(id: string, startedAt: string): Run {
  return {
    id,
    work_item_id: 'wi',
    step: 'implement',
    device_id: 'd',
    device_name: 'studio',
    session_id: 's',
    model: 'm',
    effort: 'medium',
    model_used: '',
    config_commit: '',
    status: 'succeeded',
    started_at: startedAt,
    finished_at: null,
    usage: {
      input_tokens: 0,
      output_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      estimated_cost_usd: 0,
      wall_seconds: 0,
      cost_kind: 'unknown',
    },
    context_tokens: 0,
    result: {},
    error: '',
  }
}

function audit(event: string, at: string): AuditEntry {
  return { at, event, sha: '', reason: '' }
}

function names(entries: ReturnType<typeof mergeTimeline>): string[] {
  return entries.map((entry) => (entry.kind === 'run' ? `run:${entry.run.id}` : `audit:${entry.audit.event}`))
}

describe('mergeTimeline', () => {
  it('merges runs and audit entries by time, newest first', () => {
    const merged = mergeTimeline(
      [run('r1', '2026-12-07T10:00:05Z'), run('r2', '2026-12-07T12:00:00Z')],
      [
        audit('start', '2026-12-07T10:00:00Z'),
        audit('wait_ci', '2026-12-07T11:00:00Z'),
        audit('merge', '2026-12-07T13:00:00Z'),
      ],
    )
    expect(names(merged)).toEqual(['audit:merge', 'run:r2', 'audit:wait_ci', 'run:r1', 'audit:start'])
  })

  it('does not depend on the order of the input', () => {
    const merged = mergeTimeline(
      [run('late', '2026-12-07T12:00:00Z'), run('early', '2026-12-07T08:00:00Z')],
      [audit('b', '2026-12-07T11:00:00Z'), audit('a', '2026-12-07T09:00:00Z')],
    )
    expect(names(merged)).toEqual(['run:late', 'audit:b', 'audit:a', 'run:early'])
  })

  it('treats the audit entry as earlier at the same instant', () => {
    const at = '2026-12-07T10:00:00Z'
    const merged = mergeTimeline([run('r1', at)], [audit('start', at)])
    expect(names(merged)).toEqual(['run:r1', 'audit:start'])
  })

  it('compares instants, not strings', () => {
    const merged = mergeTimeline(
      [run('r1', '2026-12-07T10:00:00.500Z')],
      [audit('before', '2026-12-07T10:00:00Z'), audit('after', '2026-12-07T11:00:01+01:00')],
    )
    expect(names(merged)).toEqual(['audit:after', 'run:r1', 'audit:before'])
  })

  it('gives every entry its own key', () => {
    const at = '2026-12-07T10:00:00Z'
    const merged = mergeTimeline([run('r1', at)], [audit('retry', at), audit('retry', at)])
    expect(new Set(merged.map((entry) => entry.key)).size).toBe(3)
  })

  it('accepts null lists, as Go sends them for an empty slice', () => {
    expect(mergeTimeline(null, null)).toEqual([])
    expect(names(mergeTimeline(undefined, [audit('create', '2026-12-07T10:00:00Z')]))).toEqual(['audit:create'])
  })
})
