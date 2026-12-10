import { afterEach, describe, expect, it, vi } from 'vitest'
import { clearErrors, errors, savingLearnings, setProposeLearnings, settings } from './state'
import { stubFetch } from './test/fetch'

afterEach(() => {
  vi.unstubAllGlobals()
  settings.value = null
  clearErrors()
})

describe('the switch "Propose learnings after a merge"', () => {
  it('sends the switch to its own route and keeps the other settings', async () => {
    const { requests } = stubFetch(() => ({ body: { propose_learnings: false } }))
    settings.value = { global_pause: true, owner_locale: 'de-DE', propose_learnings: true }
    expect(await setProposeLearnings(false)).toBe(true)
    expect(requests).toHaveLength(1)
    expect(requests[0]?.method).toBe('PUT')
    expect(requests[0]?.url).toBe('/api/v1/settings/learnings')
    expect(requests[0]?.body).toEqual({ propose_learnings: false })
    expect(settings.value).toEqual({ global_pause: true, owner_locale: 'de-DE', propose_learnings: false })
    expect(savingLearnings.value).toBe(false)
  })

  it('reports a refusal and leaves the setting as it was', async () => {
    stubFetch(() => ({ status: 500, body: { error: 'broken' } }))
    settings.value = { global_pause: false, propose_learnings: true }
    expect(await setProposeLearnings(false)).toBe(false)
    expect(settings.value.propose_learnings).toBe(true)
    expect(errors.length).toBeGreaterThan(0)
  })
})
