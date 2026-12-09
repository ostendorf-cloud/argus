import { afterEach, describe, expect, it } from 'vitest'
import type { CostKind } from '../api/types'
import { setLocale } from '../i18n'
import {
  combineCostKinds,
  formatCost,
  formatDate,
  formatDayLabel,
  formatDuration,
  formatInt,
  formatPercent,
  formatRelative,
  formatTokens,
  formatUSD,
  initials,
  shortCommit,
  splitLines,
  totalTokens,
} from './format'

// Intl puts a no-break space between a number and its unit. For a test it is a space.
const plain = (text: string): string => text.replace(/[  ]/g, ' ')

afterEach(() => setLocale('en'))

describe('formatInt', () => {
  it.each([
    [0, '0'],
    [999, '999'],
    [1000, '1,000'],
    [150000, '150,000'],
    [1234567, '1,234,567'],
    [-98765, '-98,765'],
    [1234.6, '1,235'],
  ])('%d becomes %s', (value, text) => {
    expect(formatInt(value)).toBe(text)
  })

  it('uses the separators of the active language', () => {
    setLocale('de')
    expect(formatInt(1234567)).toBe('1.234.567')
  })

  it('shows a dash for a broken number', () => {
    expect(formatInt(Number.NaN)).toBe('-')
  })
})

describe('formatTokens', () => {
  it.each([
    [0, '0'],
    [950, '950'],
    [1000, '1K'],
    [1234, '1.2K'],
    [15500, '15.5K'],
    [150000, '150K'],
    [999499, '999K'],
    [1000000, '1M'],
    [3440000, '3.4M'],
    [966000000, '966M'],
    [2500000000, '2.5B'],
  ])('%d becomes %s', (value, text) => {
    expect(formatTokens(value)).toBe(text)
  })

  it('uses the units of the active language', () => {
    setLocale('de')
    expect(plain(formatTokens(3440000))).toBe('3,4 Mio.')
  })
})

describe('cost', () => {
  const cost = (estimated_cost_usd: number, cost_kind: CostKind) => ({ estimated_cost_usd, cost_kind })

  it('marks an estimated cost with two decimals', () => {
    expect(formatCost(cost(0, 'estimated'))).toBe('est. $0.00')
    expect(formatCost(cost(12.345, 'estimated'))).toBe('est. $12.35')
    expect(formatCost(cost(1234.5, 'estimated'))).toBe('est. $1,234.50')
  })

  it('shows a reported cost as a plain amount', () => {
    expect(formatCost(cost(0.0418797, 'reported'))).toBe('$0.04')
    expect(formatCost(cost(0, 'reported'))).toBe('$0.00')
  })

  it('never shows an unknown cost as a price', () => {
    expect(formatCost(cost(0, 'unknown'))).toBe('unknown')
    setLocale('de')
    expect(formatCost(cost(0, 'unknown'))).toBe('unbekannt')
  })

  it('combines kinds like the server does', () => {
    expect(combineCostKinds(null, null)).toBe('reported')
    expect(combineCostKinds(null, 'unknown')).toBe('unknown')
    expect(combineCostKinds('unknown', 'unknown')).toBe('unknown')
    expect(combineCostKinds('reported', 'reported')).toBe('reported')
    expect(combineCostKinds('reported', 'unknown')).toBe('estimated')
    expect(combineCostKinds('estimated', 'reported')).toBe('estimated')
  })

  it('formats a fraction as a percent', () => {
    expect(formatPercent(0.24)).toBe('24%')
    expect(formatPercent(1)).toBe('100%')
  })

  it('formats a plain amount for an axis', () => {
    expect(formatUSD(2.5)).toBe('$2.50')
    expect(formatUSD(-3)).toBe('-$3.00')
  })

  it('writes the amount and the word the German way', () => {
    setLocale('de')
    expect(plain(formatCost({ estimated_cost_usd: 1234.5, cost_kind: 'estimated' }))).toBe('ca. 1.234,50 $')
  })
})

describe('formatDuration', () => {
  it.each([
    [0, '0 sec'],
    [45, '45 sec'],
    [59.6, '1 min 0 sec'],
    [192, '3 min 12 sec'],
    [3599, '59 min 59 sec'],
    [3600, '1 hr 0 min'],
    [3720, '1 hr 2 min'],
    [90061, '25 hr 1 min'],
  ])('%d seconds become %s', (seconds, text) => {
    expect(plain(formatDuration(seconds))).toBe(text)
  })

  it('uses the unit signs of the active language', () => {
    setLocale('de')
    expect(plain(formatDuration(3720))).toBe('1 Std. 2 Min.')
  })

  it('shows a dash for a negative or broken duration', () => {
    expect(formatDuration(-1)).toBe('-')
    expect(formatDuration(Number.NaN)).toBe('-')
  })
})

describe('formatRelative', () => {
  const now = new Date('2026-12-07T12:00:00Z')

  it.each([
    ['2026-12-07T11:59:40Z', 'just now'],
    ['2026-12-07T11:55:00Z', '5 min. ago'],
    ['2026-12-07T09:00:00Z', '3 hr. ago'],
    ['2026-12-05T12:00:00Z', '2 days ago'],
  ])('%s is %s', (iso, text) => {
    expect(formatRelative(iso, now)).toBe(text)
  })

  it.each([
    ['2026-12-07T11:59:40Z', 'gerade eben'],
    ['2026-12-07T11:55:00Z', 'vor 5 Min.'],
    ['2026-12-07T09:00:00Z', 'vor 3 Std.'],
    ['2026-12-05T12:00:00Z', 'vor 2 Tagen'],
  ])('%s is %s in German', (iso, text) => {
    setLocale('de')
    expect(formatRelative(iso, now)).toBe(text)
  })

  it('falls back to the date after two weeks', () => {
    expect(formatRelative('2026-10-01T12:00:00Z', now)).toBe(formatDate('2026-10-01T12:00:00Z'))
    expect(formatRelative('2026-10-01T12:00:00Z', now)).toContain('2026')
  })

  it('says never for a missing time', () => {
    expect(formatRelative(null, now)).toBe('never')
    setLocale('de')
    expect(formatRelative(null, now)).toBe('nie')
  })
})

describe('dates', () => {
  it('labels a day of the usage report in the order of the language', () => {
    expect(formatDayLabel('2026-12-07')).toBe('12/7')
    setLocale('de')
    expect(formatDayLabel('2026-12-07')).toBe('7.12.')
  })

  it('keeps a key it cannot read', () => {
    expect(formatDayLabel('soon')).toBe('soon')
  })
})

describe('helpers', () => {
  it('sums the four token kinds', () => {
    expect(
      totalTokens({
        input_tokens: 1,
        output_tokens: 20,
        cache_read_tokens: 300,
        cache_creation_tokens: 4000,
        estimated_cost_usd: 9,
        wall_seconds: 9,
        cost_kind: 'reported',
      }),
    ).toBe(4321)
  })

  it.each([
    ['Ada Lovelace', '', 'AL'],
    ['  ada  ', '', 'A'],
    ['Jean Luc van Picard', '', 'JP'],
    ['', 'owner@example.org', 'O'],
    ['', '', '?'],
  ])('makes initials of "%s" and "%s"', (name, email, expected) => {
    expect(initials(name, email)).toBe(expected)
  })

  it('shortens a commit to seven characters', () => {
    expect(shortCommit('3f9a1c2e8b7d4a6f5e0c9b8a7d6e5f4a3b2c1d0e')).toBe('3f9a1c2')
    expect(shortCommit('')).toBe('')
  })

  it('splits paths, one per line, and drops blanks', () => {
    expect(splitLines(' internal/a/ \n\n  web/\r\n\n')).toEqual(['internal/a/', 'web/'])
    expect(splitLines('')).toEqual([])
  })
})
