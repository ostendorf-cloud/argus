import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { StepSettings } from '../api/types'
import { setLocale } from '../i18n'
import { clearErrors, errors } from '../state'
import { stubFetch, type Reply } from '../test/fetch'
import StepSettingsCard from './StepSettingsCard.vue'

const initial: StepSettings = {
  steps: [
    { step: 'plan', model: 'claude-opus-5-5', effort: 'high' },
    { step: 'implement', model: 'claude-sonnet-5-5', effort: 'medium' },
    { step: 'rework', model: 'claude-sonnet-5-5', effort: 'medium' },
    { step: 'review', model: 'claude-opus-5-5', effort: 'high' },
  ],
}

beforeEach(() => clearErrors())
afterEach(() => {
  vi.unstubAllGlobals()
  setLocale('en')
})

async function open(put: (body: StepSettings) => Reply = (body) => ({ body })) {
  const seen = stubFetch((request) => (request.method === 'PUT' ? put(request.body as StepSettings) : { body: initial }))
  const view = mount(StepSettingsCard)
  await flushPromises()
  return { view, seen }
}

describe('StepSettingsCard', () => {
  it('shows one row per step with its model and effort', async () => {
    const { view } = await open()
    expect(view.findAll('fieldset')).toHaveLength(4)
    expect((view.get('[data-test="model-plan"]').element as HTMLInputElement).value).toBe('claude-opus-5-5')
    expect((view.get('[data-test="effort-implement"]').element as HTMLSelectElement).value).toBe('medium')
    expect(view.findAll('[data-test="effort-plan"] option').map((o) => o.text())).toEqual([
      'low',
      'medium',
      'high',
      'xhigh',
      'max',
    ])
    expect(view.findAll('datalist option').length).toBeGreaterThan(3)
  })

  it('saves only after a change and sends every step', async () => {
    const { view, seen } = await open()
    const save = view.get('[data-test="pipeline-save"]')
    expect(save.attributes('disabled')).toBeDefined()
    await view.get('[data-test="model-review"]').setValue('  opus  ')
    await view.get('[data-test="effort-review"]').setValue('max')
    expect(save.attributes('disabled')).toBeUndefined()
    await view.get('form').trigger('submit')
    await flushPromises()
    const put = seen.requests.find((r) => r.method === 'PUT')
    expect(put?.url).toBe('/api/v1/settings/steps')
    expect((put?.body as StepSettings).steps[3]).toEqual({ step: 'review', model: 'opus', effort: 'max' })
    expect((put?.body as StepSettings).steps).toHaveLength(4)
  })

  it('refuses a model with a character the server would refuse', async () => {
    const { view, seen } = await open()
    await view.get('[data-test="model-plan"]').setValue('opus --x')
    expect(view.find('[role="alert"]').exists()).toBe(true)
    expect(view.get('[data-test="pipeline-save"]').attributes('disabled')).toBeDefined()
    await view.get('form').trigger('submit')
    expect(seen.requests.filter((r) => r.method === 'PUT')).toHaveLength(0)
    await view.get('[data-test="model-plan"]').setValue('')
    expect(view.find('[role="alert"]').exists()).toBe(true)
  })

  it('goes back to the saved values on cancel', async () => {
    const { view } = await open()
    await view.get('[data-test="model-plan"]').setValue('sonnet')
    await view.get('[data-test="pipeline-reset"]').trigger('click')
    expect((view.get('[data-test="model-plan"]').element as HTMLInputElement).value).toBe('claude-opus-5-5')
  })

  it('reports an error of the server and keeps the edit', async () => {
    const { view } = await open(() => ({ status: 400, body: { error: 'step plan: effort is not valid' } }))
    await view.get('[data-test="effort-plan"]').setValue('low')
    await view.get('form').trigger('submit')
    await flushPromises()
    expect(errors.some((e) => e.message.includes('effort is not valid'))).toBe(true)
    expect((view.get('[data-test="effort-plan"]').element as HTMLSelectElement).value).toBe('low')
  })

  it('has German texts', async () => {
    setLocale('de')
    const { view } = await open()
    expect(view.text()).toContain('Modell')
    expect(view.text()).toContain('Aufwand')
  })
})
