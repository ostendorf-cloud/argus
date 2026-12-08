import { describe, expect, it } from 'vitest'
import { runModelLabel, stepsChanged, validModel } from './model'

describe('validModel', () => {
  it('accepts aliases and ids', () => {
    for (const ok of ['sonnet', 'opus[1m]', 'claude-opus-5-5', 'a.b_c-d', 'a'.repeat(64)]) {
      expect(validModel(ok)).toBe(true)
    }
  })

  it('refuses what the server refuses', () => {
    for (const bad of ['', 'a b', 'a;b', 'a/b', 'ä', '-x', '--help', '.x','a'.repeat(65)]) {
      expect(validModel(bad)).toBe(false)
    }
  })
})

describe('runModelLabel', () => {
  it('shows the model and the effort', () => {
    expect(runModelLabel({ model: 'claude-sonnet-5-5', effort: 'medium', model_used: '' })).toBe('claude-sonnet-5-5, medium')
  })

  it('prefers the model the stream reported', () => {
    expect(runModelLabel({ model: 'sonnet', effort: 'high', model_used: 'claude-sonnet-5-5' })).toBe(
      'claude-sonnet-5-5, high',
    )
  })

  it('says so for a run from before the settings', () => {
    expect(runModelLabel({ model: '', effort: '', model_used: '' })).toBe('model not recorded')
  })
})

describe('stepsChanged', () => {
  const base = { step: 'plan', model: 'm', effort: 'low' }
  const a = [base]
  it('compares model and effort', () => {
    expect(stepsChanged(a, [{ ...base }])).toBe(false)
    expect(stepsChanged(a, [{ ...base, effort: 'max' }])).toBe(true)
    expect(stepsChanged(a, [{ ...base, model: 'n' }])).toBe(true)
  })
})
