<script setup lang="ts">
// The subscription limit windows a device saw, such as the weekly limit. The state is the one
// of the last session, so each row says when it was seen.
import { computed } from 'vue'
import type { RateLimit } from '../api/types'
import { t } from '../i18n'
import { formatDateTime, formatPercent, formatRelative } from '../lib/format'

const props = defineProps<{ limits: RateLimit[] }>()

interface Row {
  type: string
  label: string
  percent: number | null
  text: string
  tone: 'good' | 'warn' | 'bad'
  status: string
  resets: string
  seen: string
  seenTitle: string
}

function tone(status: string): Row['tone'] {
  if (status === 'rejected') return 'bad'
  if (status === 'allowed_warning') return 'warn'
  return 'good'
}

// Only the windows seen in a real stream have a name. Any other keeps the name it came with.
function windowLabel(type: string): string {
  return type === 'seven_day' ? t('limit.sevenDay') : type
}

function statusLabel(status: string): string {
  switch (status) {
    case 'allowed':
      return t('limit.allowed')
    case 'allowed_warning':
      return t('limit.warning')
    case 'rejected':
      return t('limit.rejected')
  }
  return status
}

const rows = computed<Row[]>(() =>
  props.limits.map((limit) => {
    return {
      type: limit.type,
      label: windowLabel(limit.type),
      // The bar never goes past full, the text does not clip the number.
      percent: limit.utilization === null ? null : Math.min(Math.max(limit.utilization, 0), 1) * 100,
      text: limit.utilization === null ? t('limit.noValue') : formatPercent(limit.utilization),
      tone: tone(limit.status),
      status: statusLabel(limit.status),
      resets: limit.resets_at ? t('limit.resets', { when: formatDateTime(limit.resets_at) }) : '',
      seen: t('limit.seen', { when: formatRelative(limit.seen_at) }),
      seenTitle: formatDateTime(limit.seen_at),
    }
  }),
)
</script>

<template>
  <ul v-if="rows.length > 0" class="limits" data-test="rate-limits">
    <li v-for="row in rows" :key="row.type" :data-limit="row.type">
      <div class="line">
        <strong>{{ row.label }}</strong>
        <span class="num" data-test="limit-value">{{ row.text }}</span>
        <span v-if="row.tone !== 'good'" class="badge" :class="row.tone" data-test="limit-status">{{ row.status }}</span>
      </div>
      <div
        v-if="row.percent !== null"
        class="track"
        role="meter"
        :aria-label="row.label"
        aria-valuemin="0"
        aria-valuemax="100"
        :aria-valuenow="Math.round(row.percent)"
        :aria-valuetext="row.text"
      >
        <span class="fill" :class="row.tone" :style="{ width: `${row.percent}%` }"></span>
      </div>
      <p class="muted small">
        <span v-if="row.resets">{{ row.resets }}. </span><span :title="row.seenTitle">{{ row.seen }}</span>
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

.track {
  height: 8px;
  border-radius: 999px;
  background: var(--neutral-bg);
  overflow: hidden;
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
</style>
