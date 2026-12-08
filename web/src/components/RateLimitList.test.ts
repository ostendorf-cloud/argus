import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it } from 'vitest'
import type { RateLimit } from '../api/types'
import { setLocale } from '../i18n'
import RateLimitList from './RateLimitList.vue'

const HOUR = 3_600_000
const DAY = 24 * HOUR

function limit(fields: Partial<RateLimit> = {}): RateLimit {
  return {
    type: 'seven_day',
    status: 'allowed',
    utilization: 0.24,
    resets_at: null,
    seen_at: new Date().toISOString(),
    model: '',
    window_seconds: 7 * 86_400,
    verdict: 'unknown',
    runs_out_from: null,
    runs_out_to: null,
    lasts_until_reset: null,
    may_run_out: false,
    seen_on: 'mac',
    devices: ['mac'],
    ...fields,
  }
}

const inFuture = (ms: number): string => new Date(Date.now() + ms).toISOString()

afterEach(() => setLocale('en-US'))

describe('RateLimitList', () => {
  it('renders nothing without limits', () => {
    expect(mount(RateLimitList, { props: { limits: [] } }).find('[data-test="rate-limits"]').exists()).toBe(false)
  })

  it('shows the used share, a meter with a pace marker and the reset time', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ resets_at: inFuture(3.5 * DAY) })] } })
    expect(view.find('[data-test="limit-value"]').text()).toBe('24% used')
    const meter = view.find('[role="meter"]')
    expect(meter.attributes('aria-valuenow')).toBe('24')
    expect(meter.attributes('aria-valuetext')).toContain('An even pace would be at 50%')
    const left = view.find('[data-test="limit-pace"]').attributes('style') ?? ''
    expect(Number(/left:\s*([\d.]+)%/.exec(left)?.[1])).toBeCloseTo(50, 0)
    expect(view.find('[data-test="limit-resets"]').text()).toMatch(/^Resets on .+, in 3 days 1[12] hr\.$/)
  })

  it('names the windows, also a model specific one', () => {
    const view = mount(RateLimitList, {
      props: {
        limits: [limit({ type: 'five_hour' }), limit({ type: 'seven_day_opus', model: 'opus' }), limit({ type: 'seven_day' })],
      },
    })
    expect(view.findAll('strong').map((s) => s.text())).toEqual(['5 hour limit', 'Weekly limit, Opus', 'Weekly limit'])
  })

  it('shows the warning forecast with a badge', () => {
    const view = mount(RateLimitList, {
      props: {
        limits: [
          limit({
            verdict: 'warning',
            resets_at: inFuture(5 * DAY),
            runs_out_from: inFuture(2 * DAY + 14 * HOUR + 1000),
            runs_out_to: inFuture(3 * DAY + 13 * HOUR + 1000),
            lasts_until_reset: false,
          }),
        ],
      },
    })
    expect(view.find('[data-test="limit-forecast"]').text()).toBe('At this rate it runs out in 2 days 14 hr to 3 days 13 hr, before the reset.')
    expect(view.find('[data-test="limit-status"]').text()).toBe('Warning')
  })

  it('names one time and says may when only the faster estimate is before the reset', () => {
    const warning = limit({
      verdict: 'warning',
      resets_at: inFuture(5 * DAY),
      runs_out_from: inFuture(2 * DAY + 14 * HOUR + 1000),
      runs_out_to: inFuture(5 * DAY),
      lasts_until_reset: false,
      may_run_out: true,
    })
    const view = mount(RateLimitList, { props: { limits: [warning] } })
    expect(view.find('[data-test="limit-forecast"]').text()).toBe('At this rate it may run out in 2 days 14 hr, before the reset.')
    expect(view.find('[data-test="limit-status"]').text()).toBe('Warning')
    setLocale('de-DE')
    const german = mount(RateLimitList, { props: { limits: [warning] } })
    expect(german.find('[data-test="limit-forecast"]').text()).toBe(
      'Bei diesem Tempo ist es möglicherweise schon in 2 Tg. 14 Std. aufgebraucht, also vor dem Zurücksetzen.',
    )
  })

  it('shows the lasting forecast, the reached state and the missing data', () => {
    const view = mount(RateLimitList, {
      props: {
        limits: [
          limit({ type: 'a', verdict: 'ok', lasts_until_reset: true }),
          limit({ type: 'b', verdict: 'reached', status: 'rejected', utilization: 1, resets_at: inFuture(DAY) }),
          limit({ type: 'c', verdict: 'unknown' }),
        ],
      },
    })
    const text = (type: string, part: string): string => view.find(`[data-limit="${type}"] [data-test="${part}"]`).text()
    expect(text('a', 'limit-forecast')).toBe('At this rate it lasts until the reset.')
    expect(text('a', 'limit-status')).toBe('OK')
    expect(text('b', 'limit-forecast')).toMatch(/^Limit reached\. Sessions stop until /)
    expect(text('b', 'limit-status')).toBe('Reached')
    expect(text('c', 'limit-forecast')).toBe('Not enough data for a forecast yet.')
    expect(view.find('[data-limit="c"] [data-test="limit-status"]').exists()).toBe(false)
  })

  it('takes the badge from the verdict, not from the status', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ status: 'allowed_warning', verdict: 'ok', lasts_until_reset: true })] } })
    expect(view.find('[data-test="limit-status"]').text()).toBe('OK')
  })

  it('keeps the raw name of an unknown window and status in a neutral style', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ type: 'month_x', status: 'odd_status' })] } })
    expect(view.find('strong').text()).toBe('month_x')
    expect(view.find('[data-test="limit-raw-status"]').text()).toBe('odd_status')
    expect(view.find('[data-test="limit-raw-status"]').classes()).not.toContain('bad')
    expect(view.find('[data-test="limit-pace"]').exists()).toBe(false)
  })

  it('says when and where it was seen, and lists several devices', () => {
    const view = mount(RateLimitList, { props: { limits: [limit({ seen_on: 'mac', devices: ['linux', 'mac'] })] } })
    expect(view.text()).toContain('Last seen just now on mac.')
    expect(view.text()).toContain('Seen on linux, mac.')
    const own = mount(RateLimitList, { props: { limits: [limit()], hideDevice: true } })
    expect(own.text()).toContain('Last seen just now.')
    expect(own.text()).not.toContain(' on mac')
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
    setLocale('de-DE')
    const view = mount(RateLimitList, {
      props: { limits: [limit({ verdict: 'ok', lasts_until_reset: true, resets_at: inFuture(2 * DAY) })] },
    })
    expect(view.find('strong').text()).toBe('Wöchentliches Limit')
    expect(view.find('[data-test="limit-value"]').text()).toMatch(/^24\s%\sverbraucht$/)
    expect(view.find('[data-test="limit-forecast"]').text()).toBe('Bei diesem Tempo reicht es bis zum Zurücksetzen.')
    expect(view.find('[data-test="limit-resets"]').text()).toMatch(/^Setzt sich am .+ zurück, in /)
    expect(view.text()).toContain('Zuletzt gesehen')
  })
})
