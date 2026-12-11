import { afterEach, describe, expect, it, vi } from 'vitest'
import { clearErrors, errors, savingPlanReferences, setPlanReadsEarlierWork, settings } from './state'
import { stubFetch } from './test/fetch'

afterEach(() => {
  vi.unstubAllGlobals()
  settings.value = null
  clearErrors()
})

describe('the switch "Let the plan read repositories of earlier work"', () => {
  it('sends the switch to its own route and keeps the other settings', async () => {
    const { requests } = stubFetch(() => ({ body: { plan_reads_earlier_work: false } }))
    settings.value = { global_pause: true, plan_reads_earlier_work: true }
    expect(await setPlanReadsEarlierWork(false)).toBe(true)
    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('PUT')
    expect(requests[0]?.url).toBe('/api/v1/settings/plan-references')
    expect(requests[0]?.body).toEqual({ plan_reads_earlier_work: false })
    expect(settings.value).toEqual({ global_pause: true, plan_reads_earlier_work: false })
    expect(savingPlanReferences.value).toBe(false)
  })

  it('reports a refusal and leaves the setting as it was', async () => {
    stubFetch(() => ({ status: 500, body: { error: 'broken' } }))
    settings.value = { global_pause: false, plan_reads_earlier_work: true }
    expect(await setPlanReadsEarlierWork(false)).toBe(false)
    expect(settings.value.plan_reads_earlier_work).toBe(true)
    expect(errors.length).toBeGreaterThan(0)
  })
})
