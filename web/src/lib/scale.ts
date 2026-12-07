// Small scale helpers for the inline SVG charts.

/** The next "nice" number at or above value: 1, 2, 2.5, 5 or 10 times a power of ten. */
export function niceMax(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 1
  const power = Math.pow(10, Math.floor(Math.log10(value)))
  const fraction = value / power
  for (const step of [1, 2, 2.5, 5, 10]) {
    // The tolerance absorbs floating point noise such as 0.30000000000000004.
    if (fraction <= step * (1 + 1e-9)) return step * power
  }
  return 10 * power
}

/** Evenly spaced tick values from 0 to max, both included. */
export function ticks(max: number, count = 4): number[] {
  const steps = Math.max(1, Math.floor(count))
  const result: number[] = []
  for (let i = 0; i <= steps; i++) result.push((max * i) / steps)
  return result
}

/**
 * Ticks for a maximum that came from niceMax. The count follows the leading digits, so
 * every tick is a round number: 25M gives steps of 5M, not of 6.25M.
 */
export function niceTicks(max: number): number[] {
  if (!Number.isFinite(max) || max <= 0) return [0]
  const power = Math.pow(10, Math.floor(Math.log10(max)))
  const fraction = Math.round((max / power) * 1000) / 1000
  const count = fraction === 2.5 || fraction === 5 ? 5 : 4
  return ticks(max, count)
}

/** Maps [0, domainMax] onto [rangeStart, rangeEnd]. Values outside the domain are clamped. */
export function linear(
  domainMax: number,
  rangeStart: number,
  rangeEnd: number,
): (value: number) => number {
  return (value) => {
    if (domainMax <= 0 || !Number.isFinite(value)) return rangeStart
    const t = Math.min(1, Math.max(0, value / domainMax))
    return rangeStart + (rangeEnd - rangeStart) * t
  }
}

export interface StackSegment {
  index: number
  value: number
  start: number
  end: number
}

/** Stacks values on top of each other. Negative and broken values count as zero. */
export function stack(values: number[]): StackSegment[] {
  let sum = 0
  return values.map((raw, index) => {
    const value = Number.isFinite(raw) && raw > 0 ? raw : 0
    const start = sum
    sum += value
    return { index, value, start, end: sum }
  })
}

export interface Band {
  start: number
  width: number
}

/** Splits [rangeStart, rangeEnd] into count bands with a gap between them. */
export function bands(count: number, rangeStart: number, rangeEnd: number, gap = 2): Band[] {
  if (count <= 0) return []
  const step = (rangeEnd - rangeStart) / count
  const width = Math.max(1, step - gap)
  return Array.from({ length: count }, (_, i) => ({
    start: rangeStart + i * step + (step - width) / 2,
    width,
  }))
}

/** Indexes of the labels to draw so that at most maxLabels are shown, always with the last. */
export function labelIndexes(count: number, maxLabels: number): number[] {
  if (count <= 0) return []
  if (count <= maxLabels) return Array.from({ length: count }, (_, i) => i)
  const every = Math.ceil(count / maxLabels)
  const result: number[] = []
  for (let i = count - 1; i >= 0; i -= every) result.unshift(i)
  return result
}
