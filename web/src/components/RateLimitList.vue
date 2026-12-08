<script setup lang="ts">
// The subscription limit windows with their forecast. The server computes the verdict, so the
// badge never comes from the raw status alone.
import { computed } from 'vue'
import type { RateLimit } from '../api/types'
import { t } from '../i18n'
import { formatDateTime, formatPercent, formatRelative, formatSpan } from '../lib/format'

const props = defineProps<{
  limits: RateLimit[]
  /** Leave the device name out of the freshness line, for the card of one device. */
  hideDevice?: boolean
}>()

type Tone = 'good' | 'warn' | 'bad' | 'neutral'

interface Row {
  key: string
  type: string
  label: string
  percent: number | null
  text: string
  pace: number | null
  paceText: string
  tone: Tone
  badge: string
  rawStatus: string
  resets: string
  forecast: string
  seen: string
  seenTitle: string
  devices: string
}

const KNOWN_STATUS = ['allowed', 'allowed_warning', 'rejected']

function capitalise(text: string): string {
  const spaced = text.replace(/_/g, ' ')
  return spaced.charAt(0).toUpperCase() + spaced.slice(1)
}

// Only the windows seen in a real stream have a name. Any other keeps the name it came with.
function windowLabel(limit: RateLimit): string {
  if (limit.type === 'seven_day') return t('limit.nameWeekly')
  if (limit.type === 'five_hour') return t('limit.nameFiveHour')
  if (limit.model !== '' && limit.type.startsWith('seven_day_')) {
    return t('limit.nameWeeklyModel', { model: capitalise(limit.model) })
  }
  return limit.type
}

function badge(limit: RateLimit): { tone: Tone; text: string } {
  switch (limit.verdict) {
    case 'ok':
      return { tone: 'good', text: t('limit.badgeOk') }
    case 'warning':
      return { tone: 'warn', text: t('limit.badgeWarning') }
    case 'reached':
      return { tone: 'bad', text: t('limit.badgeReached') }
  }
  return { tone: 'neutral', text: '' }
}

function forecastLine(limit: RateLimit, now: number): string {
  if (limit.verdict === 'reached') {
    return limit.resets_at ? t('limit.reachedUntil', { date: formatDateTime(limit.resets_at) }) : t('limit.reached')
  }
  if (limit.verdict === 'warning' && limit.runs_out_from) {
    // Only the earlier end is certain: the later end is the reset, so the text names one time.
    if (limit.may_run_out) {
      return t('limit.runsOutMay', { from: formatSpan((new Date(limit.runs_out_from).getTime() - now) / 1000) })
    }
    const from = formatSpan((new Date(limit.runs_out_from).getTime() - now) / 1000)
    const to = formatSpan((new Date(limit.runs_out_to ?? limit.runs_out_from).getTime() - now) / 1000)
    return from === to ? t('limit.runsOutOne', { from }) : t('limit.runsOut', { from, to })
  }
  if (limit.verdict === 'ok' && limit.lasts_until_reset) return t('limit.lasts')
  return t('limit.noForecast')
}

const rows = computed<Row[]>(() => {
  const now = Date.now()
  return props.limits.map((limit) => {
    const fraction = limit.utilization === null ? null : Math.min(Math.max(limit.utilization, 0), 1)
    // Where usage would be now if it were spread evenly over the window.
    let pace: number | null = null
    if (limit.resets_at && limit.window_seconds > 0) {
      const end = new Date(limit.resets_at).getTime()
      pace = Math.min(Math.max(1 - (end - now) / (limit.window_seconds * 1000), 0), 1)
    }
    const b = badge(limit)
    const unknownStatus = !KNOWN_STATUS.includes(limit.status)
    const resets = limit.resets_at
      ? t('limit.resetsIn', {
          date: formatDateTime(limit.resets_at),
          duration: formatSpan((new Date(limit.resets_at).getTime() - now) / 1000),
        })
      : ''
    return {
      key: `${limit.type}|${limit.resets_at ?? ''}`,
      type: limit.type,
      label: windowLabel(limit),
      // The bar never goes past full, the text does not clip the number.
      percent: fraction === null ? null : fraction * 100,
      text: fraction === null ? t('limit.noValue') : t('limit.used', { percent: formatPercent(fraction) }),
      pace: pace === null ? null : pace * 100,
      paceText: pace === null ? '' : t('limit.pace', { percent: formatPercent(pace) }),
      tone: b.tone,
      badge: b.text,
      rawStatus: unknownStatus ? limit.status : '',
      resets,
      forecast: forecastLine(limit, now),
      seen: props.hideDevice || !limit.seen_on
        ? t('limit.seenAgo', { when: formatRelative(limit.seen_at) })
        : t('limit.seenAgoOn', { when: formatRelative(limit.seen_at), device: limit.seen_on }),
      seenTitle: formatDateTime(limit.seen_at),
      devices: !props.hideDevice && limit.devices.length > 1 ? t('limit.devices', { names: limit.devices.join(', ') }) : '',
    }
  })
})
</script>

<template>
  <ul v-if="rows.length > 0" class="limits" data-test="rate-limits">
    <li v-for="row in rows" :key="row.key" :data-limit="row.type">
      <div class="line">
        <strong>{{ row.label }}</strong>
        <span class="num" data-test="limit-value">{{ row.text }}</span>
        <span v-if="row.badge" class="badge" :class="row.tone" data-test="limit-status">{{ row.badge }}</span>
        <span v-if="row.rawStatus" class="badge neutral" data-test="limit-raw-status">{{ row.rawStatus }}</span>
      </div>
      <div
        v-if="row.percent !== null"
        class="track"
        role="meter"
        :aria-label="row.label"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-valuenow="Math.round(row.percent)"
        :aria-valuetext="row.paceText ? `${row.text}. ${row.paceText}` : row.text"
      >
        <span class="fill" :class="row.tone" :style="{ width: `${row.percent}%` }"></span>
        <span
          v-if="row.pace !== null"
          class="marker"
          data-test="limit-pace"
          :title="row.paceText"
          :style="{ left: `${row.pace}%` }"
        ></span>
      </div>
      <p v-if="row.resets" class="muted small" data-test="limit-resets">{{ row.resets }}</p>
      <p class="small" data-test="limit-forecast">{{ row.forecast }}</p>
      <p class="muted small">
        <span :title="row.seenTitle" data-test="limit-seen">{{ row.devices ? `${row.seen} ${row.devices}` : row.seen }}</span>
      </p>
    </li>
  </ul>
</template>

<style scoped>
.limits {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s4);
}

.limits li {
  display: grid;
  gap: var(--s1);
}

.line {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s3);
}

.limits p {
  margin: 0;
}

.track {
  position: relative;
  height: 8px;
  border-radius: 999px;
  background: var(--neutral-bg);
  overflow: visible;
}

.fill {
  display: block;
  height: 100%;
  border-radius: 999px;
  background: var(--series-1);
}

.fill.warn {
  background: var(--warn-dot);
}

.fill.bad {
  background: var(--bad-text);
}

/* A tick that reaches above and below the bar, so it shows on the filled part too. */
.marker {
  position: absolute;
  top: -3px;
  bottom: -3px;
  width: 2px;
  margin-left: -1px;
  background: var(--text);
}
</style>
