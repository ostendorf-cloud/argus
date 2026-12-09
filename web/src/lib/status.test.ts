import { describe, expect, it } from 'vitest'
import { reasonLabel, reasonTone, stateGroup, statusText, stepLabel } from './status'

describe('stateGroup', () => {
  it.each([
    ['waiting_owner', 'needs_me'],
    ['running', 'running'],
    ['waiting_ci', 'running'],
    ['triage', 'waiting'],
    ['ready', 'waiting'],
    ['waiting_children', 'waiting'],
    ['done', 'done'],
    ['cancelled', 'cancelled'],
    ['something_new', 'waiting'],
  ])('maps %s to %s', (phase, group) => {
    expect(stateGroup(phase)).toBe(group)
  })
})

describe('plan statuses', () => {
  it('names the plan step and the plan gate', () => {
    expect(stepLabel('plan')).toBe('plan')
    expect(reasonLabel('plan_gate')).toBe('Plan gate')
    expect(reasonTone('plan_gate')).toBe('warn')
  })

  it('reads a new idea as queued for the plan step', () => {
    expect(statusText({ phase: 'ready', next_step: 'plan', card_reason: '' })).toBe('Queued for plan')
    expect(statusText({ phase: 'running', next_step: 'plan', card_reason: '' })).toBe('Running plan')
  })

  it('reads the plan gate as waiting for the owner', () => {
    expect(statusText({ phase: 'waiting_owner', next_step: 'plan', card_reason: 'plan_gate' })).toBe(
      'Waiting for you: Plan gate',
    )
  })

  it('counts the merged slices of a parent', () => {
    expect(
      statusText({ phase: 'waiting_children', next_step: 'plan', card_reason: '', children_total: 3, children_done: 1 }),
    ).toBe('Waiting for slices, 1 of 3 merged')
  })

  it('says that a slice waits for the slices it depends on', () => {
    expect(
      statusText({ phase: 'ready', next_step: 'implement', card_reason: '', waits_for: ['a', 'b'] }),
    ).toBe('Waiting for slices it depends on (2)')
    expect(statusText({ phase: 'ready', next_step: 'implement', card_reason: '', waits_for: [] })).toBe(
      'Queued for implement',
    )
  })

  it('says that no device offers the signing key of the profile', () => {
    const wait_msg = { key: 'wait.noKeyDevice', params: { profile: 'Work', fingerprint: 'SHA256:abc' } }
    const item = { phase: 'ready', next_step: 'implement', card_reason: '', waits_for: [], wait_msg }
    expect(statusText(item)).toBe(
      'Waiting for a device with the signing key SHA256:abc of the profile "Work". Enrol a device that offers it, or change the profile of the repository.',
    )
    // A message the app does not know falls back to the plain sentence.
    expect(statusText({ ...item, wait_msg: { key: 'wait.newer' } })).toBe(
      'Waiting for a device that offers the signing key of the profile',
    )
  })
})
