<script setup lang="ts">
// Horizontal bars for a ranking. Every row carries its label and value as text,
// so the list reads without the bars as well.
import { computed } from 'vue'
import { t } from '../../i18n'
import { linear } from '../../lib/scale'

export interface HBarItem {
  key: string
  label: string
  value: number
  /** The formatted value at the end of the row. */
  text: string
  /** Extra text after the label, for example the number of runs. */
  detail?: string
  /** An in-app path the label links to. */
  to?: string
}

const props = defineProps<{ items: HBarItem[]; description: string }>()

const max = computed(() => Math.max(0, ...props.items.map((item) => item.value)))
const rows = computed(() => {
  const scale = linear(max.value, 0, 100)
  return props.items.map((item) => ({ ...item, width: item.value > 0 ? Math.max(0.8, scale(item.value)) : 0 }))
})
</script>

<template>
  <p v-if="items.length === 0" class="muted small none">{{ t('chart.noData') }}</p>
  <ul v-else class="hbars" :aria-label="description">
    <li v-for="row in rows" :key="row.key">
      <div class="line">
        <span class="label">
          <RouterLink v-if="row.to" :to="row.to">{{ row.label }}</RouterLink>
          <template v-else>{{ row.label }}</template>
          <span v-if="row.detail" class="muted small detail">{{ row.detail }}</span>
        </span>
        <span class="num value">{{ row.text }}</span>
      </div>
      <svg width="100%" height="8" aria-hidden="true">
        <rect class="track" x="0" y="0" width="100%" height="8" rx="4" />
        <rect class="bar" x="0" y="0" :width="`${row.width}%`" height="8" rx="4" />
      </svg>
    </li>
  </ul>
</template>

<style scoped>
.hbars {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 9px;
}

.line {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  gap: 12px;
  margin-bottom: 3px;
}

.label {
  min-width: 0;
  overflow-wrap: anywhere;
}

.detail {
  margin-left: 8px;
  white-space: nowrap;
}

.value {
  flex: none;
  font-weight: 600;
}

svg {
  display: block;
}

.track {
  fill: var(--surface-2);
}

.bar {
  fill: var(--series-1);
}

.none {
  padding: 12px 0;
}
</style>
