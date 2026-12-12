<script setup lang="ts">
import { computed } from 'vue'
import type { PipelineStep, Run } from '../api/types'
import { t, tn, type MessageKey } from '../i18n'
import { formatCost, formatTokens, totalTokens } from '../lib/format'
import { pipeline, type PipelineInput, type Station, type StationKey, type StationState } from '../lib/pipeline'
import AppIcon, { type IconName } from './AppIcon.vue'

// The steps of a work item as a line. The full line has a text for every state. The compact
// line is for a list row: small marks with the same information as a label.
const props = defineProps<{
  item: PipelineInput
  runs?: Run[] | null
  steps?: PipelineStep[] | null
  /** The own steps of the refinement pipeline, which read the plan before the plan approval. */
  checks?: PipelineStep[] | null
  compact?: boolean
}>()

const names: Record<Exclude<StationKey, `own:${string}` | `check:${string}`>, MessageKey> = {
  plan: 'pipeline.plan',
  approval: 'pipeline.approval',
  implement: 'pipeline.implement',
  checks: 'pipeline.checks',
  review: 'pipeline.review',
  merge: 'pipeline.merge',
  slices: 'pipeline.slices',
}

const states: Record<StationState, MessageKey> = {
  done: 'pipeline.state.done',
  current: 'pipeline.state.current',
  waiting: 'pipeline.state.waiting',
  failed: 'pipeline.state.failed',
  pending: 'pipeline.state.pending',
}

// A mark has a shape as well as a colour.
const icons: Record<StationState, IconName> = {
  done: 'check',
  current: 'play',
  waiting: 'pause',
  failed: 'close',
  pending: 'minus',
}

interface Row {
  station: Station
  name: string
  state: string
  /** The small text under the name: runs, tokens and cost, rework or merged slices. */
  notes: string[]
  /** What an own step reported, as plain text lines: the notes or the findings. */
  report: string[]
}

function nameOf(station: Station): string {
  if (station.key.startsWith('own:') || station.key.startsWith('check:')) return station.label
  return t(names[station.key as Exclude<StationKey, `own:${string}` | `check:${string}`>])
}

function report(station: Station): string[] {
  const result = station.result
  if (!result) return []
  const lines = result.summary.trim() === '' ? [] : [result.summary.trim()]
  return [...lines, ...result.findings.map((finding) => `- ${finding}`)]
}

function notes(station: Station): string[] {
  const result: string[] = []
  if (station.key === 'slices') result.push(t('work.sliceCount', { done: station.merged, total: station.total }))
  if (station.waitingCi) result.push(t('phase.waitingCi'))
  if (station.rework > 0) result.push(t('pipeline.rework', { count: station.rework }))
  if (station.runs > 0 && station.usage) {
    result.push(
      t('pipeline.runUsage', {
        runs: tn('count.runs', station.runs),
        tokens: formatTokens(totalTokens(station.usage)),
        cost: formatCost(station.usage),
      }),
    )
  }
  return result
}

const rows = computed<Row[]>(() =>
  pipeline(props.item, props.runs, props.steps, props.checks).map((station) => ({
    station,
    name: nameOf(station),
    // A check that failed blocked nothing. It is not "Stopped": the plan gate opened anyway.
    state: station.checkFailed ? t('pipeline.state.checkFailed') : t(states[station.state]),
    notes: station.checkFailed ? [...notes(station), t('pipeline.checkFailedNote')] : notes(station),
    report: report(station),
  })),
)

const summary = computed(() =>
  rows.value.map((row) => `${row.name}: ${row.state}${row.notes.length ? ` (${row.notes.join(', ')})` : ''}`).join('. '),
)
</script>

<template>
  <ol v-if="compact" class="line compact" data-test="pipeline-compact" role="img" :aria-label="summary" :title="summary">
    <li v-for="row in rows" :key="row.station.key" :class="row.station.state" :data-station="row.station.key"></li>
  </ol>

  <ol v-else class="line full" data-test="pipeline" :aria-label="t('pipeline.label')">
    <li
      v-for="row in rows"
      :key="row.station.key"
      class="station"
      :class="row.station.state"
      :data-station="row.station.key"
      :data-state="row.station.state"
      :title="[row.name, row.state, ...row.notes].join(', ')"
    >
      <span class="mark" aria-hidden="true"><AppIcon :name="icons[row.station.state]" :size="14" /></span>
      <span class="text">
        <span class="name">{{ row.name }}</span>
        <span class="state">{{ row.state }}</span>
        <span v-for="note in row.notes" :key="note" class="note num">{{ note }}</span>
        <span v-if="row.station.label" class="note" data-test="own-step">{{
          row.station.key.startsWith('check:') ? t('pipeline.check') : t('pipeline.own')
        }}</span>
        <span v-for="(line, at) in row.report" :key="at" class="note report" data-test="own-report">{{ line }}</span>
      </span>
    </li>
  </ol>
</template>

<style scoped>
.line {
  list-style: none;
  margin: 0;
  padding: 0;
}

/* Full line: a row of stations on a wide screen, a column on a phone. */
.full {
  display: grid;
  grid-auto-flow: row;
  gap: var(--s3);
}

.station {
  position: relative;
  display: flex;
  gap: var(--s3);
  align-items: flex-start;
  min-width: 0;
}

.mark {
  flex: none;
  display: grid;
  place-items: center;
  width: 26px;
  height: 26px;
  border-radius: 50%;
  border: 2px solid var(--border-strong);
  color: var(--muted);
  background: var(--surface);
}

.text {
  display: grid;
  gap: 1px;
  min-width: 0;
}

.name {
  font-weight: 600;
  overflow-wrap: anywhere;
}

.state,
.note {
  font-size: 0.82rem;
  color: var(--muted);
}

.report {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.station.done .mark {
  background: var(--good-bg);
  border-color: var(--good-dot);
  color: var(--good-text);
}

.station.current .mark {
  background: var(--accent-soft);
  border-color: var(--accent);
  color: var(--accent-soft-text);
}

.station.waiting .mark {
  background: var(--warn-bg);
  border-color: var(--warn-dot);
  color: var(--warn-text);
}

.station.failed .mark {
  background: var(--bad-bg);
  border-color: var(--bad-dot);
  color: var(--bad-text);
}

.station.pending .name {
  color: var(--muted);
  font-weight: 500;
}

@media (min-width: 700px) {
  .full {
    grid-auto-flow: column;
    grid-auto-columns: minmax(0, 1fr);
    gap: var(--s2);
  }

  .station {
    flex-direction: column;
    gap: var(--s2);
    padding-top: 0;
  }

  /* The connector runs from the mark to the next station. */
  .station:not(:last-child)::after {
    content: '';
    position: absolute;
    top: 12px;
    left: 32px;
    right: -4px;
    height: 2px;
    background: var(--border-strong);
  }

  .station.done:not(:last-child)::after {
    background: var(--good-dot);
  }
}

/* Compact line: one small mark per station. The shape tells the state, not the colour alone. */
.compact {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.compact li {
  box-sizing: border-box;
  width: 10px;
  height: 10px;
  border: 2px solid var(--border-strong);
  border-radius: 50%;
}

.compact li.done {
  background: var(--good-dot);
  border-color: var(--good-dot);
}

.compact li.current {
  border-color: var(--accent);
  background: radial-gradient(circle, var(--accent) 35%, transparent 40%);
}

.compact li.waiting {
  border-color: var(--warn-dot);
  background: var(--warn-dot);
  border-radius: 2px;
  transform: rotate(45deg);
}

.compact li.failed {
  border-color: var(--bad-dot);
  background: var(--bad-dot);
  border-radius: 1px;
}

.compact li.pending {
  background: transparent;
}
</style>
