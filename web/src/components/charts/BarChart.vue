<script setup lang="ts">
// Vertical bars, stacked when an item has more than one value. One y axis from zero.
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { t } from '../../i18n'
import { bands, labelIndexes, linear, niceMax, niceTicks, stack } from '../../lib/scale'

export interface BarSeries {
  name: string
  /** A CSS colour, usually a custom property. */
  color: string
}

export interface BarItem {
  key: string
  /** Shown on the x axis when there is room. */
  label: string
  /** Shown in the readout line. */
  title: string
  /** One value per series, in series order. */
  values: number[]
  /** A note for the readout, for example "over the limit". */
  note?: string
  /** Paints the whole bar in the limit colour. The note says why. */
  flagged?: boolean
}

const props = withDefaults(
  defineProps<{
    series: BarSeries[]
    items: BarItem[]
    formatValue: (value: number) => string
    formatTick?: (value: number) => string
    limit?: { value: number; label: string }
    showLabels?: boolean
    height?: number
    description: string
  }>(),
  { formatTick: undefined, limit: undefined, showLabels: true, height: 200 },
)

const root = ref<HTMLElement | null>(null)
const width = ref(640)
const active = ref<number | null>(null)
let observer: ResizeObserver | null = null

onMounted(() => {
  if (!root.value) return
  width.value = Math.max(240, root.value.clientWidth || 640)
  if (typeof ResizeObserver === 'undefined') return
  observer = new ResizeObserver((entries) => {
    const box = entries[0]?.contentRect
    if (box && box.width > 0) width.value = Math.max(240, Math.round(box.width))
  })
  observer.observe(root.value)
})

onBeforeUnmount(() => observer?.disconnect())

const tickText = computed(() => props.formatTick ?? props.formatValue)
const totals = computed(() => props.items.map((item) => stack(item.values).at(-1)?.end ?? 0))
const yMax = computed(() => niceMax(Math.max(0, ...totals.value, props.limit?.value ?? 0)))
const yTicks = computed(() => niceTicks(yMax.value))

// The axis gets the room its longest label needs: "25M" is short, "150.000" is not.
const leftMargin = computed(() => {
  const longest = Math.max(0, ...yTicks.value.map((tick) => tickText.value(tick).length))
  return Math.max(36, Math.round(longest * 6.6) + 12)
})
const margin = computed(() => ({ top: 14, right: 6, bottom: props.showLabels ? 20 : 6, left: leftMargin.value }))
const plot = computed(() => ({
  left: margin.value.left,
  right: width.value - margin.value.right,
  top: margin.value.top,
  bottom: props.height - margin.value.bottom,
}))

const y = computed(() => linear(yMax.value, plot.value.bottom, plot.value.top))

const slots = computed(() => bands(props.items.length, plot.value.left, plot.value.right, 0))

/** A column with a rounded top and a square foot. */
function column(x: number, top: number, w: number, bottom: number, round: boolean): string {
  const h = bottom - top
  const r = round ? Math.min(4, w / 2, h) : 0
  return `M${x},${bottom} V${top + r} Q${x},${top} ${x + r},${top} H${x + w - r} Q${x + w},${top} ${x + w},${top + r} V${bottom} Z`
}

const bars = computed(() =>
  props.items.map((item, index) => {
    const slot = slots.value[index] ?? { start: 0, width: 0 }
    // A bar is at most 24 px thick and leaves a 2 px gap to its neighbour.
    const w = Math.max(1, Math.min(24, slot.width - 2))
    const x = slot.start + (slot.width - w) / 2
    const segments = stack(item.values).filter((segment) => segment.value > 0)
    const last = segments.length - 1
    return {
      item,
      slot,
      center: slot.start + slot.width / 2,
      paths: segments.map((segment, position) => {
        const bottom = y.value(segment.start)
        // A 2 px gap in the surface colour separates stacked segments.
        const gap = position < last && bottom - y.value(segment.end) > 3 ? 2 : 0
        const top = Math.min(bottom, y.value(segment.end) + gap)
        return {
          d: column(x, top, w, bottom, position === last),
          color: item.flagged ? 'var(--chart-limit)' : (props.series[segment.index]?.color ?? 'var(--series-1)'),
        }
      }),
    }
  }),
)

const xLabels = computed(() => {
  if (!props.showLabels) return []
  const room = Math.max(2, Math.floor((plot.value.right - plot.value.left) / 54))
  return labelIndexes(props.items.length, room).map((index) => ({
    x: bars.value[index]?.center ?? 0,
    text: props.items[index]?.label ?? '',
  }))
})

const activeItem = computed(() => (active.value === null ? null : (props.items[active.value] ?? null)))
const activeTotal = computed(() => (active.value === null ? 0 : (totals.value[active.value] ?? 0)))
</script>

<template>
  <div ref="root" class="chart">
    <p v-if="items.length === 0" class="muted small none">{{ t('chart.noData') }}</p>
    <template v-else>
      <svg
        :width="width"
        :height="height"
        :viewBox="`0 0 ${width} ${height}`"
        role="img"
        :aria-label="description"
        @pointerleave="active = null"
      >
        <g class="grid">
          <template v-for="tick in yTicks" :key="tick">
            <line :x1="plot.left" :x2="plot.right" :y1="y(tick)" :y2="y(tick)" />
            <text :x="plot.left - 6" :y="y(tick)" text-anchor="end" dominant-baseline="middle">
              {{ tickText(tick) }}
            </text>
          </template>
        </g>

        <rect
          v-if="active !== null && bars[active]"
          class="highlight"
          :x="bars[active]!.slot.start"
          :y="plot.top"
          :width="bars[active]!.slot.width"
          :height="plot.bottom - plot.top"
        />

        <g v-for="bar in bars" :key="bar.item.key">
          <path v-for="(segment, index) in bar.paths" :key="index" :d="segment.d" :fill="segment.color" />
        </g>

        <g v-if="limit" class="limit">
          <line :x1="plot.left" :x2="plot.right" :y1="y(limit.value)" :y2="y(limit.value)" />
          <text :x="plot.right" :y="y(limit.value) - 4" text-anchor="end">{{ limit.label }}</text>
        </g>

        <g class="grid">
          <text v-for="label in xLabels" :key="label.x" :x="label.x" :y="height - 5" text-anchor="middle">
            {{ label.text }}
          </text>
        </g>

        <!-- The hit area is the whole slot, far larger than the bar. -->
        <rect
          v-for="(bar, index) in bars"
          :key="`hit-${bar.item.key}`"
          class="hit"
          :x="bar.slot.start"
          :y="plot.top"
          :width="bar.slot.width"
          :height="plot.bottom - plot.top"
          @pointerenter="active = index"
          @pointerdown="active = index"
        />
      </svg>

      <p class="readout small" aria-live="off">
        <template v-if="activeItem">
          <strong>{{ activeItem.title }}</strong>
          <template v-if="series.length > 1">
            <span v-for="(entry, index) in series" :key="entry.name" class="pair">
              <span class="swatch" :class="`s${index + 1}`"></span>
              {{ entry.name }} <span class="num">{{ formatValue(activeItem.values[index] ?? 0) }}</span>
            </span>
            <span class="pair">{{ t('chart.total') }} <span class="num">{{ formatValue(activeTotal) }}</span></span>
          </template>
          <span v-else class="num">{{ formatValue(activeTotal) }}</span>
          <span v-if="activeItem.note">{{ activeItem.note }}</span>
        </template>
        <span v-else class="muted">{{ t('chart.readoutHint') }}</span>
      </p>
    </template>
  </div>
</template>

<style scoped>
.chart {
  min-width: 0;
}

svg {
  display: block;
  max-width: 100%;
  touch-action: pan-y;
}

.grid line {
  stroke: var(--chart-grid);
  stroke-width: 1;
}

.grid text,
.limit text {
  fill: var(--muted);
  font-size: 11px;
  font-variant-numeric: tabular-nums;
}

.limit line {
  stroke: var(--chart-limit);
  stroke-width: 1.5;
}

.limit text {
  fill: var(--text);
  font-weight: 600;
  paint-order: stroke;
  stroke: var(--surface);
  stroke-width: 3px;
}

.highlight {
  fill: var(--surface-2);
}

.hit {
  fill: transparent;
  cursor: default;
}

.readout {
  display: flex;
  flex-wrap: wrap;
  gap: 2px 12px;
  min-height: 2.9em;
  margin-top: 4px;
}

.pair {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  white-space: nowrap;
}

.none {
  padding: 24px 0;
  text-align: center;
}
</style>
