import { describe, expect, it } from 'vitest'
import { bands, labelIndexes, linear, niceMax, niceTicks, stack, ticks } from './scale'

describe('niceMax', () => {
  it.each([
    [0, 1],
    [-5, 1],
    [0.3, 0.5],
    [1, 1],
    [1.1, 2],
    [2.2, 2.5],
    [42, 50],
    [50, 50],
    [51, 100],
    [150000, 200000],
    [168000, 200000],
    [2400000, 2500000],
  ])('%d rounds up to %d', (value, expected) => {
    expect(niceMax(value)).toBeCloseTo(expected, 9)
  })

  it('is never below the value', () => {
    for (const value of [0.07, 3, 7.5, 99, 101, 123456, 9999999]) {
      expect(niceMax(value)).toBeGreaterThanOrEqual(value)
    }
  })

  it('handles broken input', () => {
    expect(niceMax(Number.NaN)).toBe(1)
    expect(niceMax(Number.POSITIVE_INFINITY)).toBe(1)
  })
})

describe('ticks', () => {
  it('spreads ticks from zero to the maximum', () => {
    expect(ticks(200, 4)).toEqual([0, 50, 100, 150, 200])
    expect(ticks(1, 2)).toEqual([0, 0.5, 1])
  })

  it('always has both ends', () => {
    expect(ticks(10, 0)).toEqual([0, 10])
  })
})

describe('niceTicks', () => {
  it.each([
    [1, [0, 0.25, 0.5, 0.75, 1]],
    [2, [0, 0.5, 1, 1.5, 2]],
    [25_000_000, [0, 5_000_000, 10_000_000, 15_000_000, 20_000_000, 25_000_000]],
    [50, [0, 10, 20, 30, 40, 50]],
    [200_000, [0, 50_000, 100_000, 150_000, 200_000]],
    [10, [0, 2.5, 5, 7.5, 10]],
  ])('%d gives round steps', (max, expected) => {
    const result = niceTicks(max)
    expect(result).toHaveLength(expected.length)
    result.forEach((tick, index) => expect(tick).toBeCloseTo(expected[index] ?? -1, 9))
  })

  it('has only the zero for an empty axis', () => {
    expect(niceTicks(0)).toEqual([0])
  })
})

describe('linear', () => {
  it('maps the domain onto the range', () => {
    const x = linear(100, 0, 500)
    expect(x(0)).toBe(0)
    expect(x(50)).toBe(250)
    expect(x(100)).toBe(500)
  })

  it('supports an inverted range for a y axis', () => {
    const y = linear(200, 180, 20)
    expect(y(0)).toBe(180)
    expect(y(200)).toBe(20)
    expect(y(100)).toBe(100)
  })

  it('clamps values outside the domain', () => {
    const x = linear(10, 0, 100)
    expect(x(-5)).toBe(0)
    expect(x(25)).toBe(100)
  })

  it('stays at the start for an empty domain or a broken value', () => {
    expect(linear(0, 7, 100)(5)).toBe(7)
    expect(linear(10, 7, 100)(Number.NaN)).toBe(7)
  })
})

describe('stack', () => {
  it('puts each value on top of the one before', () => {
    expect(stack([10, 5, 0, 20])).toEqual([
      { index: 0, value: 10, start: 0, end: 10 },
      { index: 1, value: 5, start: 10, end: 15 },
      { index: 2, value: 0, start: 15, end: 15 },
      { index: 3, value: 20, start: 15, end: 35 },
    ])
  })

  it('counts negative and broken values as zero', () => {
    const result = stack([4, -3, Number.NaN, 1])
    expect(result.map((segment) => segment.value)).toEqual([4, 0, 0, 1])
    expect(result.at(-1)?.end).toBe(5)
  })

  it('returns nothing for no values', () => {
    expect(stack([])).toEqual([])
  })
})

describe('bands', () => {
  it('splits the range evenly and centres each band in its slot', () => {
    expect(bands(4, 0, 100, 5)).toEqual([
      { start: 2.5, width: 20 },
      { start: 27.5, width: 20 },
      { start: 52.5, width: 20 },
      { start: 77.5, width: 20 },
    ])
  })

  it('keeps a band at least one unit wide', () => {
    expect(bands(100, 0, 100, 2).every((band) => band.width === 1)).toBe(true)
  })

  it('returns nothing for no items', () => {
    expect(bands(0, 0, 100)).toEqual([])
  })
})

describe('labelIndexes', () => {
  it('labels everything when there is room', () => {
    expect(labelIndexes(3, 5)).toEqual([0, 1, 2])
  })

  it('thins the labels out and keeps the last one', () => {
    expect(labelIndexes(14, 5)).toEqual([1, 4, 7, 10, 13])
    const many = labelIndexes(90, 6)
    expect(many.length).toBeLessThanOrEqual(6)
    expect(many.at(-1)).toBe(89)
  })

  it('returns nothing for no items', () => {
    expect(labelIndexes(0, 5)).toEqual([])
  })
})
