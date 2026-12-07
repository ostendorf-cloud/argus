import type { Usage } from '../api/types'

function group(digits: string): string {
  return digits.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
}

/** 1234567 becomes "1,234,567". Independent of the browser locale. */
export function formatInt(value: number): string {
  if (!Number.isFinite(value)) return '-'
  const rounded = Math.round(value)
  const sign = rounded < 0 ? '-' : ''
  return sign + group(String(Math.abs(rounded)))
}

function trim(value: number, digits: number): string {
  return value.toFixed(digits).replace(/\.0+$/, '')
}

/** Compact token count: 950, 1.2k, 150k, 3.4M. */
export function formatTokens(value: number): string {
  if (!Number.isFinite(value)) return '-'
  const abs = Math.abs(value)
  if (abs < 1000) return String(Math.round(value))
  if (abs < 999_950) return trim(value / 1000, abs < 100_000 ? 1 : 0) + 'k'
  if (abs < 999_950_000) return trim(value / 1_000_000, abs < 100_000_000 ? 1 : 0) + 'M'
  return trim(value / 1_000_000_000, 1) + 'B'
}

/** Plain dollar amount with two decimals, for axis ticks. */
export function formatUSD(value: number): string {
  if (!Number.isFinite(value)) return '-'
  const fixed = Math.abs(value).toFixed(2)
  const [whole = '0', cents = '00'] = fixed.split('.')
  return `${value < 0 ? '-' : ''}$${group(whole)}.${cents}`
}

/** Cost is always an estimate, so the text says so. */
export function formatCost(value: number): string {
  return `est. ${formatUSD(value)}`
}

/** Seconds as "45s", "3m 12s" or "1h 02m". */
export function formatDuration(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds < 0) return '-'
  const total = Math.round(seconds)
  if (total < 60) return `${total}s`
  const minutes = Math.floor(total / 60)
  if (minutes < 60) return `${minutes}m ${String(total % 60).padStart(2, '0')}s`
  const hours = Math.floor(minutes / 60)
  return `${hours}h ${String(minutes % 60).padStart(2, '0')}m`
}

export function totalTokens(usage: Usage): number {
  return (
    usage.input_tokens +
    usage.output_tokens +
    usage.cache_read_tokens +
    usage.cache_creation_tokens
  )
}

/** "just now", "5 min ago", "3 h ago", "2 d ago", then the date. */
export function formatRelative(iso: string | null | undefined, now: Date = new Date()): string {
  if (!iso) return 'never'
  const then = new Date(iso)
  if (Number.isNaN(then.getTime())) return '-'
  const seconds = Math.round((now.getTime() - then.getTime()) / 1000)
  if (seconds < 45) return 'just now'
  if (seconds < 3600) return `${Math.max(1, Math.round(seconds / 60))} min ago`
  if (seconds < 86_400) return `${Math.round(seconds / 3600)} h ago`
  if (seconds < 14 * 86_400) return `${Math.round(seconds / 86_400)} d ago`
  return then.toISOString().slice(0, 10)
}

/** Local date and time, "2026-12-07 14:05". */
export function formatDateTime(iso: string | null | undefined): string {
  if (!iso) return '-'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '-'
  const p = (n: number): string => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}`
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
