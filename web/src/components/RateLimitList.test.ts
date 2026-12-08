import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it } from 'vitest'
import type { RateLimit } from '../api/types'
import { setLocale } from '../i18n'
import RateLimitList from './RateLimitList.vue'

function limit(fields: Partial<RateLimit> = {}): RateLimit {
  return {
    type: 'seven_day',
    status: 'allowed',
    utilization: 0.24,
    resets_at: null,
    seen_at: new Date().toISOString(),
    ...fields,
  }
}

afterEach(() => setLocale('en'))

describe('RateLimitList', () => {
  it('renders nothing without limits', () => {
    expect(mount(RateLimitList, { props: { limits: [] } }).find('[data-test="rate-limits"]').exists()).toBe(false)
  })

  it('shows the percent, a meter and the reset time', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ resets_at: '2026-12-15T12:00:00Z' })] } })
    expect(view.find('[data-test="limit-value"]').text()).toBe('24%')
    const meter = view.find('[role="meter"]')
    expect(meter.attributes('aria-valuenow')).toBe('24')
    expect(meter.attributes('aria-valuetext')).toBe('24%')
    expect(view.text()).toContain('Resets')
  })

  it('names a warning and a reached limit in words', () => {
    const view = mount(RateLimitList, {
      props: { limits: [limit({ status: 'allowed_warning', utilization: 0.85 }), limit({ type: 'other', status: 'rejected', utilization: 1 })] },
    })
    const states = view.findAll('[data-test="limit-status"]').map((s) => s.text())
    expect(states).toEqual(['Near the limit', 'Limit reached'])
  })

  it('keeps the name of a window it does not know', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ type: 'seven_day_opus' })] } })
    expect(view.find('strong').text()).toBe('seven_day_opus')
  })

  it('shows no meter without a value and clamps one above 100 percent', () => {
    const view = mount(RateLimitList, {
      props: { limits: [limit({ utilization: null }), limit({ type: 'big', utilization: 1.4 })] },
    })
    expect(view.find('[data-limit="seven_day"] [role="meter"]').exists()).toBe(false)
    expect(view.find('[data-limit="seven_day"] [data-test="limit-value"]').text()).toBe('no value')
    expect(view.find('[data-limit="big"] [role="meter"]').attributes('aria-valuenow')).toBe('100')
  })

  it('speaks German', () => {
    setLocale('de')
    const view = mount(RateLimitList, { props: { limits: [limit({ status: 'rejected' })] } })
    expect(view.find('strong').text()).toBe('Wochenlimit')
    expect(view.find('[data-test="limit-status"]').text()).toBe('Limit erreicht')
  })
})
