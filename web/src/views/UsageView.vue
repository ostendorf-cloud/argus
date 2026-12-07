<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Usage, UsageBucket, UsageReport } from '../api/types'
import BarChart, { type BarItem, type BarSeries } from '../components/charts/BarChart.vue'
import HBarList, { type HBarItem } from '../components/charts/HBarList.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import {
  formatCost,
  formatDateTime,
  formatDuration,
  formatInt,
  formatTokens,
  formatUSD,
  totalTokens,
} from '../lib/format'
import { usePolling } from '../lib/poll'
import { stepLabel } from '../lib/status'
import { reportError } from '../state'

const CONTEXT_LIMIT = 150_000
const ranges = [7, 14, 30, 90]

const days = ref(14)
const metric = ref<'cost' | 'tokens'>('cost')
const report = ref<UsageReport | null>(null)

async function load(): Promise<void> {
  const wanted = days.value
  try {
    const result = await api.usage(wanted)
    if (wanted !== days.value) return
    report.value = result
  } catch (cause) {
    reportError(cause)
  }
}

usePolling(load)
watch(days, () => void load())

// Fixed order: a token kind keeps its colour everywhere.
const tokenSeries: BarSeries[] = [
  { name: 'Input', color: 'var(--series-1)' },
  { name: 'Output', color: 'var(--series-2)' },
  { name: 'Cache read', color: 'var(--series-3)' },
  { name: 'Cache creation', color: 'var(--series-4)' },
]
const costSeries: BarSeries[] = [{ name: 'Cost', color: 'var(--series-1)' }]
const contextSeries: BarSeries[] = [{ name: 'Context', color: 'var(--series-1)' }]

function tokenValues(usage: Usage): number[] {
  return [usage.input_tokens, usage.output_tokens, usage.cache_read_tokens, usage.cache_creation_tokens]
}

const dayBuckets = computed<UsageBucket[]>(() => report.value?.days ?? [])

const totals = computed(() => {
  const sum: Usage = {
    input_tokens: 0,
    output_tokens: 0,
    cache_read_tokens: 0,
    cache_creation_tokens: 0,
    estimated_cost_usd: 0,
    wall_seconds: 0,
  }
  let runs = 0
  for (const bucket of dayBuckets.value) {
    sum.input_tokens += bucket.usage.input_tokens
    sum.output_tokens += bucket.usage.output_tokens
    sum.cache_read_tokens += bucket.usage.cache_read_tokens
    sum.cache_creation_tokens += bucket.usage.cache_creation_tokens
    sum.estimated_cost_usd += bucket.usage.estimated_cost_usd
    sum.wall_seconds += bucket.usage.wall_seconds
    runs += bucket.runs
  }
  return { usage: sum, runs }
})

const tiles = computed(() => {
  const { usage, runs } = totals.value
  const tokens = (value: number) => ({ text: formatTokens(value), title: `${formatInt(value)} tokens` })
  return [
    { name: 'Cost', text: formatCost(usage.estimated_cost_usd), title: 'An estimate, not an invoice' },
    { name: 'All tokens', ...tokens(totalTokens(usage)) },
    { name: 'Input', ...tokens(usage.input_tokens) },
    { name: 'Output', ...tokens(usage.output_tokens) },
    { name: 'Cache read', ...tokens(usage.cache_read_tokens) },
    { name: 'Cache creation', ...tokens(usage.cache_creation_tokens) },
    { name: 'Runs', text: formatInt(runs), title: '' },
    { name: 'Session time', text: formatDuration(usage.wall_seconds), title: '' },
  ]
})

const tokenDays = computed<BarItem[]>(() =>
  dayBuckets.value.map((bucket) => ({
    key: bucket.key,
    label: bucket.key.slice(5),
    title: bucket.key,
    values: tokenValues(bucket.usage),
    note: `${bucket.runs} ${bucket.runs === 1 ? 'run' : 'runs'}`,
  })),
)

const costDays = computed<BarItem[]>(() =>
  dayBuckets.value.map((bucket) => ({
    key: bucket.key,
    label: bucket.key.slice(5),
    title: bucket.key,
    values: [bucket.usage.estimated_cost_usd],
    note: `${bucket.runs} ${bucket.runs === 1 ? 'run' : 'runs'}`,
  })),
)

const contextRuns = computed<BarItem[]>(() =>
  [...(report.value?.recent_runs ?? [])].reverse().map((run) => ({
    key: run.id,
    label: '',
    title: `${stepLabel(run.step)}, ${formatDateTime(run.finished_at ?? run.started_at)}`,
    values: [run.context_tokens],
    flagged: run.context_tokens > CONTEXT_LIMIT,
    note: [run.model || 'default model', run.context_tokens > CONTEXT_LIMIT ? 'over the 150,000 line' : '']
      .filter((part) => part !== '')
      .join(', '),
  })),
)

const overLimit = computed(() => contextRuns.value.filter((run) => run.flagged).length)

function ranking(
  buckets: UsageBucket[] | null | undefined,
  label: (bucket: UsageBucket) => string,
  to?: (bucket: UsageBucket) => string,
): HBarItem[] {
  const value = (bucket: UsageBucket): number =>
    metric.value === 'cost' ? bucket.usage.estimated_cost_usd : totalTokens(bucket.usage)
  return [...(buckets ?? [])]
    .sort((a, b) => value(b) - value(a))
    .map((bucket) => ({
      key: bucket.key,
      label: label(bucket),
      value: value(bucket),
      text: metric.value === 'cost' ? formatCost(value(bucket)) : `${formatTokens(value(bucket))} tokens`,
      detail: `${bucket.runs} ${bucket.runs === 1 ? 'run' : 'runs'}`,
      to: to?.(bucket),
    }))
}

const byRepository = computed(() => ranking(report.value?.by_repository, (b) => b.label || b.key))
const byStep = computed(() => ranking(report.value?.by_step, (b) => stepLabel(b.label || b.key)))
const byModel = computed(() => ranking(report.value?.by_model, (b) => b.label || b.key || 'unknown'))
const byWorkItem = computed(() =>
  ranking(
    report.value?.by_work_item,
    (b) => b.label || b.key,
    (b) => `/work/${b.key}`,
  ),
)
</script>

<template>
  <PageHeader title="Usage" description="Tokens and estimated cost, measured per run.">
    <template #actions>
      <div class="segmented" role="group" aria-label="Range in days">
        <button
          v-for="range in ranges"
          :key="range"
          type="button"
          :aria-pressed="days === range"
          @click="days = range"
        >
          {{ range }} d
        </button>
      </div>
    </template>
  </PageHeader>

  <div class="page wide usage">
    <SkeletonList v-if="report === null" :rows="4" tall label="Loading usage" />

    <EmptyState
      v-else-if="totals.runs === 0 && contextRuns.length === 0"
      icon="usage"
      title="No run in this range"
      hint="Usage shows up here as soon as a step has run."
    >
      <RouterLink class="btn" to="/work">Look at the work</RouterLink>
    </EmptyState>

    <template v-else>
      <dl class="tiles">
        <div v-for="tile in tiles" :key="tile.name" class="card">
          <dt>{{ tile.name }}</dt>
          <dd class="num" :title="tile.title || undefined">{{ tile.text }}</dd>
        </div>
      </dl>
      <p class="muted small">
        Totals of the last {{ days }} days. Cost is an estimate, not an invoice.
      </p>

      <section class="card stack" aria-labelledby="tokens-heading">
        <div class="row spread">
          <h2 id="tokens-heading">Tokens per day</h2>
          <ul class="legend" aria-label="Token kinds">
            <li v-for="(entry, index) in tokenSeries" :key="entry.name">
              <span class="swatch" :class="`s${index + 1}`"></span>{{ entry.name }}
            </li>
          </ul>
        </div>
        <BarChart
          :series="tokenSeries"
          :items="tokenDays"
          :format-value="formatTokens"
          description="Stacked bars: tokens per day by kind"
        />
        <details>
          <summary class="small">Show as table</summary>
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th scope="col">Day</th>
                  <th scope="col">Runs</th>
                  <th scope="col">Input</th>
                  <th scope="col">Output</th>
                  <th scope="col">Cache read</th>
                  <th scope="col">Cache creation</th>
                  <th scope="col">Cost</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="bucket in dayBuckets" :key="bucket.key">
                  <th scope="row">{{ bucket.key }}</th>
                  <td>{{ bucket.runs }}</td>
                  <td>{{ formatInt(bucket.usage.input_tokens) }}</td>
                  <td>{{ formatInt(bucket.usage.output_tokens) }}</td>
                  <td>{{ formatInt(bucket.usage.cache_read_tokens) }}</td>
                  <td>{{ formatInt(bucket.usage.cache_creation_tokens) }}</td>
                  <td>{{ formatCost(bucket.usage.estimated_cost_usd) }}</td>
                </tr>
              </tbody>
            </table>
          </div>
        </details>
      </section>

      <section class="card stack" aria-labelledby="cost-heading">
        <h2 id="cost-heading">Estimated cost per day</h2>
        <BarChart
          :series="costSeries"
          :items="costDays"
          :format-value="formatCost"
          :format-tick="formatUSD"
          :height="170"
          description="Bars: estimated cost per day"
        />
      </section>

      <section class="card stack" aria-labelledby="context-heading">
        <h2 id="context-heading">Context size per run</h2>
        <p class="muted small">
          The last {{ contextRuns.length }} finished runs, oldest on the left.
          {{ overLimit === 0 ? 'None is' : `${overLimit} ${overLimit === 1 ? 'is' : 'are'}` }}
          over the line of {{ formatInt(CONTEXT_LIMIT) }} tokens.
        </p>
        <BarChart
          :series="contextSeries"
          :items="contextRuns"
          :format-value="(value: number) => `${formatInt(value)} tokens`"
          :format-tick="formatTokens"
          :limit="{ value: CONTEXT_LIMIT, label: '150,000' }"
          :show-labels="false"
          :height="170"
          description="Bars: context size of the recent runs with the 150,000 token line"
        />
      </section>

      <div class="toolbar where">
        <h2>Where it goes</h2>
        <div class="segmented" role="group" aria-label="Measure for the rankings">
          <button type="button" :aria-pressed="metric === 'cost'" @click="metric = 'cost'">Cost</button>
          <button type="button" :aria-pressed="metric === 'tokens'" @click="metric = 'tokens'">Tokens</button>
        </div>
      </div>

      <div class="rankings">
        <section class="card stack" aria-labelledby="by-repo-heading">
          <h3 id="by-repo-heading">By repository</h3>
          <HBarList :items="byRepository" description="Usage by repository" />
        </section>
        <section class="card stack" aria-labelledby="by-step-heading">
          <h3 id="by-step-heading">By step</h3>
          <HBarList :items="byStep" description="Usage by step" />
        </section>
        <section class="card stack" aria-labelledby="by-model-heading">
          <h3 id="by-model-heading">By model</h3>
          <HBarList :items="byModel" description="Usage by model" />
        </section>
        <section class="card stack" aria-labelledby="by-item-heading">
          <h3 id="by-item-heading">By work item, top {{ byWorkItem.length }}</h3>
          <HBarList :items="byWorkItem" description="Usage by work item" />
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
.tiles {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin: 0;
}

/* Eight tiles: two, four or eight in a row, never seven and one. */
.usage {
  container-type: inline-size;
}

@container (min-width: 620px) {
  .tiles {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}

@container (min-width: 1180px) {
  .tiles {
    grid-template-columns: repeat(8, minmax(0, 1fr));
  }
}

.tiles .card {
  padding: 10px 12px;
}

.tiles dt {
  font-size: 0.8rem;
  color: var(--muted);
}

.tiles dd {
  margin: 0;
  font-size: 1.2rem;
  font-weight: 650;
  white-space: nowrap;
}

.legend {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: 2px 14px;
  font-size: 0.85rem;
}

.legend li {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.where {
  margin-top: 8px;
}

.rankings {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 340px), 1fr));
  gap: 16px;
  align-items: start;
}

.table-wrap {
  overflow-x: auto;
}

table {
  border-collapse: collapse;
  font-size: 0.85rem;
  font-variant-numeric: tabular-nums;
  width: 100%;
}

th,
td {
  padding: 3px 10px;
  text-align: right;
  white-space: nowrap;
  border-bottom: 1px solid var(--border);
}

th:first-child {
  text-align: left;
}

thead th {
  color: var(--muted);
  font-weight: 600;
}
</style>
