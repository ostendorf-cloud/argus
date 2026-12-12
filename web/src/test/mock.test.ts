import { describe, expect, it } from 'vitest'
import type { Card, Repository, WorkItem, WorkItemDetail } from '../api/types'
import { handle } from '../../mock/handler'

// The mock is what the owner clicks through without a server. These checks keep it complete:
// every phase and every card reason has an example, and every example can be opened.
const get = <T>(url: string): T => handle('GET', url, undefined, true).body as T
const post = (url: string, body: unknown) => handle('POST', url, body, true)

describe('mock data', () => {
  const items = get<WorkItem[]>('/api/v1/work-items?state=all')
  const cards = get<Card[]>('/api/v1/cards?state=all')

  it('has a work item in every phase', () => {
    const phases = new Set(items.map((item) => item.phase))
    for (const phase of ['ready', 'running', 'waiting_ci', 'waiting_owner', 'waiting_children', 'done', 'cancelled']) {
      expect(phases.has(phase), phase).toBe(true)
    }
    const steps = new Set(items.filter((item) => item.phase === 'running').map((item) => item.next_step))
    for (const step of ['plan', 'implement', 'review', 'rework', 'session_read']) expect(steps.has(step), step).toBe(true)
  })

  it('has a card of every reason', () => {
    const reasons = new Set(cards.map((card) => card.reason))
    for (const reason of [
      'question', 'budget', 'attempts', 'rework_cap', 'unavailable', 'plan_gate', 'commit_signature', 'commit_subject',
      'branch_ready', 'concept_stale', 'pipeline_stale', 'learning_proposals',
    ]) {
      expect(reasons.has(reason), reason).toBe(true)
    }
  })

  it('has one signature card with the option to sign again and one without', () => {
    const signature = cards.filter((card) => card.reason === 'commit_signature')
    const offers = signature.map((card) => (card.options ?? []).some((option) => option.key === 'resign'))
    expect(offers).toContain(true)
    expect(offers).toContain(false)
  })

  it('opens every work item', () => {
    for (const item of items) {
      const detail = get<WorkItemDetail>(`/api/v1/work-items/${item.id}`)
      expect(detail.id).toBe(item.id)
    }
  })

  it('has the careful preset with a fork, and a repository without pull requests', () => {
    const repositories = get<Repository[]>('/api/v1/repositories')
    expect(repositories.some((r) => r.policy.pull_request_mode === 'none' && r.policy.fork !== '')).toBe(true)
    expect(repositories.some((r) => r.policy.pull_request_mode === 'none' && r.policy.fork === '')).toBe(true)
  })

  it('shows several pipelines in the usage', () => {
    const report = get<{ by_pipeline_step: { pipeline?: string }[] }>('/api/v1/usage?days=30')
    const pipelines = new Set(report.by_pipeline_step.map((entry) => entry.pipeline).filter(Boolean))
    expect(pipelines.size).toBeGreaterThanOrEqual(3)
  })

  it('answers a branch ready card like the server: the work is done', () => {
    const card = cards.find((c) => c.reason === 'branch_ready')!
    const answered = post(`/api/v1/cards/${card.id}/answer`, { answer: 'The work is done' })
    expect(answered.status).toBe(200)
    expect(get<WorkItemDetail>(`/api/v1/work-items/${card.work_item_id}`).phase).toBe('done')
    expect(post(`/api/v1/cards/${card.id}/answer`, { answer: 'again' }).status).toBe(409)
  })

  it('cancels the item when the card is answered with the cancel option', () => {
    const card = cards.find((c) => c.reason === 'commit_subject')!
    expect(post(`/api/v1/cards/${card.id}/answer`, { answer: 'Cancel the work item' }).status).toBe(200)
    expect(get<WorkItemDetail>(`/api/v1/work-items/${card.work_item_id}`).phase).toBe('cancelled')
  })
})
