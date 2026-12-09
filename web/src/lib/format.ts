// Numbers, dates and durations in the active language, through Intl.
import type { CostKind, Usage } from '../api/types'
import { locale, t } from '../i18n'

const numberFormats = new Map<string, Intl.NumberFormat>()
const dateFormats = new Map<string, Intl.DateTimeFormat>()
const relativeFormats = new Map<string, Intl.RelativeTimeFormat>()

function number(kind: string, options: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = `${locale.value}|${kind}`
  let format = numberFormats.get(key)
  if (!format) {
    format = new Intl.NumberFormat(locale.value, options)
    numberFormats.set(key, format)
  }
  return format
}

function date(kind: string, options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `${locale.value}|${kind}`
  let format = dateFormats.get(key)
  if (!format) {
    format = new Intl.DateTimeFormat(locale.value, options)
    dateFormats.set(key, format)
  }
  return format
}

/** 1234567 becomes "1,234,567" in English and "1.234.567" in German. */
export function formatInt(value: number): string {
  if (!Number.isFinite(value)) return '-'
  return number('int', { maximumFractionDigits: 0 }).format(Math.round(value))
}

/** Compact token count: 950, 1.2K, 150K, 3.4M. */
export function formatTokens(value: number): string {
  if (!Number.isFinite(value)) return '-'
  // One decimal while the number in front of the unit is short: 1.2K, 15.5K, but 150K.
  const abs = Math.abs(value)
  const mantissa = abs < 1000 ? abs : abs / Math.pow(1000, Math.floor(Math.log10(abs) / 3))
  const digits = abs >= 1000 && mantissa < 100 ? 1 : 0
  return number(`compact${digits}`, { notation: 'compact', maximumFractionDigits: digits }).format(value)
}

/** Plain dollar amount with two decimals, for axis ticks. */
export function formatUSD(value: number): string {
  if (!Number.isFinite(value)) return '-'
  return number('usd', { style: 'currency', currency: 'USD' }).format(value)
}

/**
 * The cost as the kind says. An unknown cost is a word, never "$0.00". An estimate carries
 * "est." or "ca.". A reported cost is the plain amount.
 */
export function formatCost(usage: Pick<Usage, 'estimated_cost_usd' | 'cost_kind'>): string {
  if (usage.cost_kind === 'unknown') return t('cost.unknown')
  const amount = formatUSD(usage.estimated_cost_usd)
  return usage.cost_kind === 'estimated' ? t('cost.estimate', { amount }) : amount
}

/**
 * The kind of a sum of two costs: unknown only when neither part has a figure, estimated when
 * a figure is missing or estimated, reported when both are reported. Null is the empty sum.
 */
export function combineCostKinds(a: CostKind | null, b: CostKind | null): CostKind {
  if (a === null) return b ?? 'reported'
  if (b === null || a === b) return a
  return 'estimated'
}

/** A fraction of 1 as a whole percent: 0.24 becomes "24%". */
export function formatPercent(fraction: number): string {
  if (!Number.isFinite(fraction)) return '-'
  return number('percent', { style: 'percent', maximumFractionDigits: 0 }).format(fraction)
}

function unit(value: number, name: 'day' | 'hour' | 'minute' | 'second'): string {
  return number(`unit-${name}`, { style: 'unit', unit: name, unitDisplay: 'short' }).format(value)
}

/** Seconds as "45 sec", "3 min 12 sec" or "1 hr 2 min", with the unit signs of the language. */
export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '-'
  const total = Math.round(seconds)
  if (total < 60) return unit(total, 'second')
  const minutes = Math.floor(total / 60)
  if (minutes < 60) return `${unit(minutes, 'minute')} ${unit(total % 60, 'second')}`
  return `${unit(Math.floor(minutes / 60), 'hour')} ${unit(minutes % 60, 'minute')}`
}

/**
 * A span of seconds in its two largest units, such as "2 days 14 hr", "5 hr 20 min" or "12 min". It is for spans that
 * lie ahead, such as the time until a reset. A negative span gives "0m".
 */
export function formatSpan(seconds: number): string {
  if (!Number.isFinite(seconds)) return '-'
  const minutes = Math.max(0, Math.round(seconds / 60))
  const days = Math.floor(minutes / 1440)
  const hours = Math.floor((minutes % 1440) / 60)
  if (days > 0) return hours > 0 ? `${unit(days, 'day')} ${unit(hours, 'hour')}` : unit(days, 'day')
  if (hours > 0) return minutes % 60 > 0 ? `${unit(hours, 'hour')} ${unit(minutes % 60, 'minute')}` : unit(hours, 'hour')
  return unit(minutes, 'minute')
}

export function totalTokens(usage: Usage): number {
  return (
    usage.input_tokens +
    usage.output_tokens +
    usage.cache_read_tokens +
    usage.cache_creation_tokens
  )
}

/** "just now", "5 min. ago", "3 hr. ago", "2 days ago", then the date. */
export function formatRelative(iso: string | null | undefined, now: Date = new Date()): string {
  if (!iso) return t('time.never')
  const then = new Date(iso)
  if (Number.isNaN(then.getTime())) return '-'
  const seconds = Math.round((now.getTime() - then.getTime()) / 1000)
  if (seconds < 45) return t('time.justNow')

  let relative = relativeFormats.get(locale.value)
  if (!relative) {
    relative = new Intl.RelativeTimeFormat(locale.value, { numeric: 'always', style: 'short' })
    relativeFormats.set(locale.value, relative)
  }
  if (seconds < 3600) return relative.format(-Math.max(1, Math.round(seconds / 60)), 'minute')
  if (seconds < 86_400) return relative.format(-Math.round(seconds / 3600), 'hour')
  if (seconds < 14 * 86_400) return relative.format(-Math.round(seconds / 86_400), 'day')
  return formatDate(iso)
}

/** The first seven characters of a commit SHA. An empty value stays empty. */
export function shortCommit(sha: string): string {
  return sha.slice(0, 7)
}

/** Date and time in the local time zone, for example "Dec 7, 2026, 2:05 PM". */
export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '-'
  const value = new Date(iso)
  if (Number.isNaN(value.getTime())) return '-'
  return date('datetime', { dateStyle: 'medium', timeStyle: 'short' }).format(value)
}

/** The date alone, for example "Dec 7, 2026". */
export function formatDate(iso: string | null | undefined): string {
  if (!iso) return '-'
  const value = new Date(iso)
  if (Number.isNaN(value.getTime())) return '-'
  return date('date', { dateStyle: 'medium' }).format(value)
}

/** A day key of the usage report, "2026-12-07", as a short axis label such as "12/7". */
export function formatDayLabel(day: string): string {
  const value = new Date(`${day}T00:00:00Z`)
  if (Number.isNaN(value.getTime())) return day
  return date('day', { month: 'numeric', day: 'numeric', timeZone: 'UTC' }).format(value)
}

/** A day key in full, for a readout or a table. */
export function formatDay(day: string): string {
  const value = new Date(`${day}T00:00:00Z`)
  if (Number.isNaN(value.getTime())) return day
  return date('dayfull', { dateStyle: 'medium', timeZone: 'UTC' }).format(value)
}

/** Up to two letters for an avatar: "Ada Lovelace" gives "AL". Falls back to the email. */
export function initials(name: string, email = ''): string {
  const words = name.trim().split(/\s+/).filter((word) => word !== '')
  const first = words[0]
  if (first === undefined) return email.trim().charAt(0).toUpperCase() || '?'
  const last = words.length > 1 ? (words[words.length - 1] ?? '') : ''
  return (first.charAt(0) + last.charAt(0)).toUpperCase()
}

/** One path per line becomes a clean list. */
export function splitLines(text: string): string[] {
  return text
    .split('\n')
    .map((line) => line.trim())
    .filter((line) => line !== '')
}
