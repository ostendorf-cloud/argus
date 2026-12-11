<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { CostKind, RateLimit, Usage, UsageBucket, UsageReport } from '../api/types'
import BarChart, { type BarItem, type BarSeries } from '../components/charts/BarChart.vue'
import HBarList, { type HBarItem } from '../components/charts/HBarList.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import PageHeader from '../components/PageHeader.vue'
import RateLimitList from '../components/RateLimitList.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn } from '../i18n'
import {
  combineCostKinds,
  formatCost,
  formatDateTime,
  formatDay,
  formatDayLabel,
  formatDuration,
  formatInt,
  formatTokens,
  formatUSD,
  totalTokens,
} from '../lib/format'
import { runModelLabel } from '../lib/model'
import { usePolling } from '../lib/poll'
import { stepLabel } from '../lib/status'
import { reportError } from '../state'

const CONTEXT_LIMIT = 150_000
const ranges = [7, 14, 30, 90]

const days = ref(14)
const metric = ref<'cost' | 'tokens'>('cost')
const report = ref<UsageReport | null>(null)
const failed = ref(false)
const limits = ref<RateLimit[]>([])

async function load(): Promise<void> {
  const wanted = days.value
  try {
    const [result, list] = await Promise.all([api.usage(wanted), api.limits()])
    if (wanted !== days.value) return
    report.value = result
    limits.value = list
    failed.value = false
  } catch (cause) {
    failed.value = true
    reportError(cause)
  }
}

function retry(): void {
  failed.value = false
  void load()
}

usePolling(load)
watch(days, () => void load())

// Fixed order: a token kind keeps its colour everywhere.
const tokenSeries = computed<BarSeries[]>(() => [
  { name: t('usage.input'), color: 'var(--series-1)' },
  { name: t('usage.output'), color: 'var(--series-2)' },
  { name: t('usage.cacheRead'), color: 'var(--series-3)' },
  { name: t('usage.cacheCreation'), color: 'var(--series-4)' },
])
const costSeries = computed<BarSeries[]>(() => [{ name: t('work.colCost'), color: 'var(--series-1)' }])
const contextSeries = computed<BarSeries[]>(() => [{ name: t('usage.contextSeries'), color: 'var(--series-1)' }])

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
    cost_kind: 'reported',
  }
  let kind: CostKind | null = null
  let runs = 0
  for (const bucket of dayBuckets.value) {
    // A day without runs is an exact zero and says nothing about the kind.
    if (bucket.runs > 0) kind = combineCostKinds(kind, bucket.usage.cost_kind)
    sum.input_tokens += bucket.usage.input_tokens
    sum.output_tokens += bucket.usage.output_tokens
    sum.cache_read_tokens += bucket.usage.cache_read_tokens
    sum.cache_creation_tokens += bucket.usage.cache_creation_tokens
    sum.estimated_cost_usd += bucket.usage.estimated_cost_usd
    sum.wall_seconds += bucket.usage.wall_seconds
    runs += bucket.runs
  }
  sum.cost_kind = kind ?? 'reported'
  return { usage: sum, runs }
})

const tiles = computed(() => {
  const { usage, runs } = totals.value
  const tokens = (value: number) => ({ text: formatTokens(value), title: tn('count.tokens', value) })
  return [
    { name: t('work.colCost'), text: formatCost(usage), title: t('usage.costNote') },
    { name: t('usage.allTokens'), ...tokens(totalTokens(usage)) },
    { name: t('usage.input'), ...tokens(usage.input_tokens) },
    { name: t('usage.output'), ...tokens(usage.output_tokens) },
    { name: t('usage.cacheRead'), ...tokens(usage.cache_read_tokens) },
    { name: t('usage.cacheCreation'), ...tokens(usage.cache_creation_tokens) },
    { name: t('usage.runsLabel'), text: formatInt(runs), title: '' },
    { name: t('usage.sessionTime'), text: formatDuration(usage.wall_seconds), title: '' },
  ]
})

const tokenDays = computed<BarItem[]>(() =>
  dayBuckets.value.map((bucket) => ({
    key: bucket.key,
    label: formatDayLabel(bucket.key),
    title: formatDay(bucket.key),
    values: tokenValues(bucket.usage),
    note: tn('count.runs', bucket.runs),
  })),
)

const costDays = computed<BarItem[]>(() =>
  dayBuckets.value.map((bucket) => ({
    key: bucket.key,
    label: formatDayLabel(bucket.key),
    title: formatDay(bucket.key),
    values: [bucket.usage.estimated_cost_usd],
    note: [tn('count.runs', bucket.runs), costNote(bucket)].filter((part) => part !== '').join(', '),
  })),
)

/** A day with an estimated or unknown cost says so next to its bar. */
function costNote(bucket: UsageBucket): string {
  if (bucket.runs === 0) return ''
  if (bucket.usage.cost_kind === 'estimated') return t('cost.noteEstimated')
  if (bucket.usage.cost_kind === 'unknown') return t('cost.noteUnknown')
  return ''
}

const contextRuns = computed<BarItem[]>(() =>
  [...(report.value?.recent_runs ?? [])].reverse().map((run) => ({
    key: run.id,
    label: '',
    title: `${stepLabel(run.step)}, ${formatDateTime(run.finished_at ?? run.started_at)}`,
    values: [run.context_tokens],
    flagged: run.context_tokens > CONTEXT_LIMIT,
    note: [
      runModelLabel(run),
      run.context_tokens > CONTEXT_LIMIT ? t('usage.overLine', { limit: formatInt(CONTEXT_LIMIT) }) : '',
    ]
      .filter((part) => part !== '')
      .join(', '),
  })),
)

const overLimit = computed(() => contextRuns.value.filter((run) => run.flagged).length)

function ranking(
  buckets: UsageBucket[] | null | undefined,
  label: (bucket: UsageBucket) => string,
  to?: (bucket: UsageBucket) => string | undefined,
): HBarItem[] {
  const value = (bucket: UsageBucket): number =>
    metric.value === 'cost' ? bucket.usage.estimated_cost_usd : totalTokens(bucket.usage)
  return [...(buckets ?? [])]
    .sort((a, b) => value(b) - value(a))
    .map((bucket) => ({
      key: bucket.key,
      label: label(bucket),
      value: value(bucket),
      text:
        metric.value === 'cost'
          ? formatCost(bucket.usage)
          : t('usage.tokensCompact', { tokens: formatTokens(value(bucket)) }),
      detail: tn('count.runs', bucket.runs),
      to: to?.(bucket),
    }))
}

const byRepository = computed(() => ranking(report.value?.by_repository, (b) => b.label || b.key))
const byStep = computed(() => ranking(report.value?.by_step, (b) => stepLabel(b.label || b.key)))
// A step id of a pipeline reads "pipeline / id". The plan step has no pipeline and shows its id.
// A run without a step id stands under the name of its step type.
const byPipelineStep = computed(() =>
  ranking(report.value?.by_pipeline_step, (b) =>
    b.step_id ? (b.pipeline ? `${b.pipeline} / ${b.step_id}` : b.step_id) : stepLabel(b.label),
  ),
)
const byModel = computed(() =>
  ranking(report.value?.by_model, (b) => b.label || b.key || t('usage.unknownModel')),
)
const byWorkItem = computed(() =>
  ranking(
    report.value?.by_work_item,
    (b) => (b.deleted ? t('usage.deletedItem', { title: b.label || b.key }) : b.label || b.key),
    // A deleted work item has no page, so its row has no link.
    (b) => (b.deleted ? undefined : lp(`/work/${b.key}`)),
  ),
)
</script>

<template>
  <PageHeader :title="t('nav.usage')" :description="t('usage.description')" width="wide">
    <template #actions>
      <div class="segmented" role="group" :aria-label="t('usage.rangeLabel')">
        <button
          v-for="range in ranges"
          :key="range"
          type="button"
          :aria-pressed="days === range"
          :aria-label="tn('count.days', range)"
          @click="days = range"
        >
          {{ t('usage.rangeShort', { days: range }) }}
        </button>
      </div>
    </template>
  </PageHeader>

  <div class="page wide usage">
    <section v-if="report !== null" class="card stack limits" aria-labelledby="limits-heading" data-test="limits">
      <h2 id="limits-heading">{{ t('limit.heading') }}</h2>
      <p v-if="limits.length === 0" class="muted small" data-test="limits-none">{{ t('limit.none') }}</p>
      <RateLimitList v-else :limits="limits" />
    </section>

    <LoadFailed v-if="report === null && failed" @retry="retry" />
    <SkeletonList v-else-if="report === null" :rows="4" tall :label="t('usage.loading')" />

    <EmptyState
      v-else-if="totals.runs === 0 && contextRuns.length === 0"
      icon="usage"
      :title="t('usage.emptyTitle')"
      :hint="t('usage.emptyHint')"
    >
      <RouterLink class="btn" :to="lp('/work')">{{ t('inbox.emptyAction') }}</RouterLink>
    </EmptyState>

    <template v-else>
      <div class="stack tiles-block">
        <dl class="tiles">
          <div v-for="tile in tiles" :key="tile.name" class="card">
            <dt>{{ tile.name }}</dt>
            <dd class="num" :title="tile.title || undefined">{{ tile.text }}</dd>
          </div>
        </dl>
        <p class="muted small">{{ t('usage.totalsNote', { days: tn('count.days', days) }) }}</p>
      </div>

      <div class="charts">
        <section class="card stack span" aria-labelledby="tokens-heading">
          <div class="row spread">
            <h2 id="tokens-heading">{{ t('usage.tokensPerDay') }}</h2>
            <ul class="legend" :aria-label="t('usage.tokenKinds')">
              <li v-for="(entry, index) in tokenSeries" :key="entry.name">
                <span class="swatch" :class="`s${index + 1}`"></span>{{ entry.name }}
              </li>
            </ul>
          </div>
          <BarChart
            :series="tokenSeries"
            :items="tokenDays"
            :format-value="formatTokens"
            :description="t('usage.tokensChart')"
          />
          <details>
            <summary class="small">{{ t('usage.showTable') }}</summary>
            <div class="table-wrap scroll-hint">
              <table>
                <thead>
                  <tr>
                    <th scope="col">{{ t('usage.colDay') }}</th>
                    <th scope="col">{{ t('usage.runsLabel') }}</th>
                    <th v-for="entry in tokenSeries" :key="entry.name" scope="col">{{ entry.name }}</th>
                    <th scope="col">{{ t('work.colCost') }}</th>
                  </tr>
                </thead>
                <tbody>
                  <tr v-for="bucket in dayBuckets" :key="bucket.key">
                    <th scope="row">{{ formatDay(bucket.key) }}</th>
                    <td>{{ bucket.runs }}</td>
                    <td>{{ formatInt(bucket.usage.input_tokens) }}</td>
                    <td>{{ formatInt(bucket.usage.output_tokens) }}</td>
                    <td>{{ formatInt(bucket.usage.cache_read_tokens) }}</td>
                    <td>{{ formatInt(bucket.usage.cache_creation_tokens) }}</td>
                    <td>{{ bucket.runs === 0 ? formatUSD(0) : formatCost(bucket.usage) }}</td>
                  </tr>
                </tbody>
              </table>
            </div>
          </details>
        </section>

        <section class="card stack" aria-labelledby="cost-heading">
          <h2 id="cost-heading">{{ t('usage.costPerDay') }}</h2>
          <BarChart
            :series="costSeries"
            :items="costDays"
            :format-value="formatUSD"
            :format-tick="formatUSD"
            :height="190"
            :description="t('usage.costChart')"
          />
        </section>

        <section class="card stack" aria-labelledby="context-heading">
          <h2 id="context-heading">{{ t('usage.contextPerRun') }}</h2>
          <p class="muted small">
            {{ tn('count.contextIntro', contextRuns.length) }}
            {{ tn('count.contextOver', overLimit, { limit: formatInt(CONTEXT_LIMIT) }) }}
          </p>
          <BarChart
            :series="contextSeries"
            :items="contextRuns"
            :format-value="(value: number) => tn('count.tokens', value)"
            :format-tick="formatTokens"
            :limit="{ value: CONTEXT_LIMIT, label: formatInt(CONTEXT_LIMIT) }"
            :show-labels="false"
            :height="190"
            :description="t('usage.contextChart', { limit: formatInt(CONTEXT_LIMIT) })"
          />
        </section>
      </div>

      <div class="toolbar where">
        <h2 class="section-title">{{ t('usage.whereHeading') }}</h2>
        <div class="segmented" role="group" :aria-label="t('usage.metricLabel')">
          <button type="button" :aria-pressed="metric === 'cost'" @click="metric = 'cost'">
            {{ t('work.colCost') }}
          </button>
          <button type="button" :aria-pressed="metric === 'tokens'" @click="metric = 'tokens'">
            {{ t('work.colTokens') }}
          </button>
        </div>
      </div>

      <div class="rankings">
        <section class="card stack" aria-labelledby="by-repo-heading">
          <h3 id="by-repo-heading">{{ t('usage.byRepository') }}</h3>
          <HBarList :items="byRepository" :description="t('usage.byRepository')" />
        </section>
        <section class="card stack" aria-labelledby="by-step-heading">
          <h3 id="by-step-heading">{{ t('usage.byStep') }}</h3>
          <HBarList :items="byStep" :description="t('usage.byStep')" />
        </section>
        <section class="card stack" aria-labelledby="by-pipeline-step-heading" data-test="by-pipeline-step">
          <h3 id="by-pipeline-step-heading">{{ t('usage.byPipelineStep') }}</h3>
          <HBarList :items="byPipelineStep" :description="t('usage.byPipelineStep')" />
        </section>
        <section class="card stack" aria-labelledby="by-model-heading">
          <h3 id="by-model-heading">{{ t('usage.byModel') }}</h3>
          <HBarList :items="byModel" :description="t('usage.byModel')" />
        </section>
        <section class="card stack" aria-labelledby="by-item-heading">
          <h3 id="by-item-heading">{{ t('usage.byWorkItem', { count: byWorkItem.length }) }}</h3>
          <HBarList :items="byWorkItem" :description="t('usage.byWorkItem', { count: byWorkItem.length })" />
        </section>
      </div>
    </template>
  </div>
</template>

<style scoped>
/* Eight tiles: two, four or eight in a row, never seven and one. */
.usage {
  container-type: inline-size;
}

.tiles-block {
  gap: var(--s2);
}

.tiles {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: var(--s3);
  margin: 0;
}

@container (min-width: 620px) {
  .tiles {
    grid-template-columns: repeat(4, minmax(0, 1fr));
  }
}

@container (min-width: 1240px) {
  .tiles {
    grid-template-columns: repeat(8, minmax(0, 1fr));
  }
}

.tiles .card {
  padding: var(--s4);
  min-width: 0;
}

.tiles dt {
  font-size: 0.82rem;
  color: var(--muted);
}

.tiles dd {
  margin: var(--s1) 0 0;
  font-size: 1.3rem;
  font-weight: 650;
  overflow-wrap: anywhere;
}

/* The two smaller charts stand side by side where there is room. */
.charts {
  display: grid;
  gap: var(--s5);
  grid-template-columns: minmax(0, 1fr);
}

@container (min-width: 1100px) {
  .charts {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .charts .span {
    grid-column: 1 / -1;
  }
}

.legend {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1) var(--s4);
  font-size: 0.87rem;
}

.legend li {
  display: inline-flex;
  align-items: center;
  gap: var(--s2);
}

.where {
  margin-top: var(--s3);
}

.rankings {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 360px), 1fr));
  gap: var(--s5);
  align-items: start;
}

.table-wrap {
  overflow-x: auto;
}

table {
  border-collapse: collapse;
  font-size: 0.87rem;
  font-variant-numeric: tabular-nums;
  width: 100%;
}

th,
td {
  padding: var(--s2) var(--s3);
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
