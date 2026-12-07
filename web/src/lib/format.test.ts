import { describe, expect, it } from 'vitest'
import {
  formatCost,
  formatDuration,
  formatInt,
  formatRelative,
  formatTokens,
  formatUSD,
  initials,
  splitLines,
  totalTokens,
} from './format'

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

  it('shows a dash for a broken number', () => {
    expect(formatInt(Number.NaN)).toBe('-')
  })
})

describe('formatTokens', () => {
  it.each([
    [0, '0'],
    [950, '950'],
    [1000, '1k'],
    [1234, '1.2k'],
    [15500, '15.5k'],
    [150000, '150k'],
    [999499, '999k'],
    [999950, '1M'],
    [1000000, '1M'],
    [3440000, '3.4M'],
    [966000000, '966M'],
    [2500000000, '2.5B'],
  ])('%d becomes %s', (value, text) => {
    expect(formatTokens(value)).toBe(text)
  })
})

describe('cost', () => {
  it('marks the cost as an estimate with two decimals', () => {
    expect(formatCost(0)).toBe('est. $0.00')
    expect(formatCost(1.005)).toBe('est. $1.00')
    expect(formatCost(12.345)).toBe('est. $12.35')
    expect(formatCost(1234.5)).toBe('est. $1,234.50')
  })

  it('formats a plain amount for an axis', () => {
    expect(formatUSD(2.5)).toBe('$2.50')
    expect(formatUSD(-3)).toBe('-$3.00')
  })
})

describe('formatDuration', () => {
  it.each([
    [0, '0s'],
    [45, '45s'],
    [59.6, '1m 00s'],
    [192, '3m 12s'],
    [3599, '59m 59s'],
    [3600, '1h 00m'],
    [3720, '1h 02m'],
    [90061, '25h 01m'],
  ])('%d seconds become %s', (seconds, text) => {
    expect(formatDuration(seconds)).toBe(text)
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
    ['2026-12-07T11:55:00Z', '5 min ago'],
    ['2026-12-07T09:00:00Z', '3 h ago'],
    ['2026-12-05T12:00:00Z', '2 d ago'],
    ['2026-10-01T08:00:00Z', '2026-10-01'],
  ])('%s is %s', (iso, text) => {
    expect(formatRelative(iso, now)).toBe(text)
  })

  it('says never for a missing time', () => {
    expect(formatRelative(null, now)).toBe('never')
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
      }),
    ).toBe(4321)
  })

  it.each([
    ['Ada Lovelace', '', 'AL'],
    ['  simon  ', '', 'S'],
    ['Jean Luc van Picard', '', 'JP'],
    ['', 'owner@example.org', 'O'],
    ['', '', '?'],
  ])('makes initials of "%s" and "%s"', (name, email, expected) => {
    expect(initials(name, email)).toBe(expected)
  })

  it('splits paths, one per line, and drops blanks', () => {
    expect(splitLines(' internal/a/ \n\n  web/\r\n\n')).toEqual(['internal/a/', 'web/'])
    expect(splitLines('')).toEqual([])
  })
})
