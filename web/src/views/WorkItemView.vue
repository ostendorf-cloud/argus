<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api, ApiError } from '../api/client'
import type { Card, WorkItemDetail } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import InboxCard from '../components/InboxCard.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import {
  formatCost,
  formatDateTime,
  formatDuration,
  formatInt,
  formatTokens,
  totalTokens,
} from '../lib/format'
import { usePolling } from '../lib/poll'
import { isFinished, phaseTone, priorityLabel, runTone, statusText, stepLabel } from '../lib/status'
import { mergeTimeline } from '../lib/timeline'
import { reportError } from '../state'

const props = defineProps<{ id: string }>()

const item = ref<WorkItemDetail | null>(null)
const missing = ref(false)
const busy = ref(false)

async function load(): Promise<void> {
  const wanted = props.id
  try {
    const detail = await api.workItem(wanted)
    if (wanted !== props.id) return
    item.value = detail
    missing.value = false
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 404) missing.value = true
    reportError(cause)
  }
}

const refresh = usePolling(load)
watch(
  () => props.id,
  () => {
    item.value = null
    missing.value = false
    void load()
  },
)

const timeline = computed(() => mergeTimeline(item.value?.runs, item.value?.audit))
const cards = computed<Card[]>(() => item.value?.cards ?? [])
const finished = computed(() => (item.value ? isFinished(item.value.phase) : true))

function runSeconds(startedAt: string, finishedAt: string | null, wallSeconds: number): number {
  if (wallSeconds > 0) return wallSeconds
  const end = finishedAt ? new Date(finishedAt).getTime() : Date.now()
  return Math.max(0, (end - new Date(startedAt).getTime()) / 1000)
}

async function setPaused(paused: boolean): Promise<void> {
  busy.value = true
  try {
    await api.pauseWorkItem(props.id, { paused })
    await refresh()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function cancel(): Promise<void> {
  if (!item.value) return
  if (!window.confirm(`Cancel "${item.value.title}"? A running step is stopped.`)) return
  busy.value = true
  try {
    await api.cancelWorkItem(props.id)
    await refresh()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <PageHeader :title="item?.title ?? (missing ? 'Not found' : 'Work item')" keep-title>
    <template #above>
      <p class="crumbs small">
        <RouterLink to="/work">Work</RouterLink>
        <span v-if="item" class="muted"> / {{ item.repository_name }}</span>
      </p>
    </template>
    <template v-if="item && !finished" #actions>
      <button type="button" class="btn" :disabled="busy" @click="setPaused(!item.paused)">
        <AppIcon :name="item.paused ? 'play' : 'pause'" :size="18" />
        {{ item.paused ? 'Resume' : 'Pause' }}
      </button>
      <button type="button" class="btn danger" :disabled="busy" @click="cancel">Cancel</button>
    </template>
  </PageHeader>

  <div class="page">
    <EmptyState
      v-if="missing"
      icon="work"
      title="This work item does not exist"
      hint="Check the link, or pick the item from the list."
    >
      <RouterLink class="btn" to="/work">Back to the work</RouterLink>
    </EmptyState>
    <SkeletonList v-else-if="item === null" :rows="5" label="Loading the work item" />

    <template v-else>

      <section class="card stack" aria-label="Status">
        <div class="row">
          <span class="badge" :class="phaseTone(item.phase)">{{ statusText(item) }}</span>
          <span v-if="item.paused" class="badge warn">Paused</span>
        </div>
        <dl class="facts">
          <div>
            <dt>Pull request</dt>
            <dd>
              <a v-if="item.pr_url" :href="item.pr_url" target="_blank" rel="noopener noreferrer"
                >#{{ item.pr_number }}</a
              >
              <template v-else>None yet</template>
            </dd>
          </div>
          <div>
            <dt>Branch</dt>
            <dd class="mono">{{ item.branch || '-' }}</dd>
          </div>
          <div>
            <dt>Head commit</dt>
            <dd class="mono">{{ item.head_sha ? item.head_sha.slice(0, 10) : '-' }}</dd>
          </div>
          <div>
            <dt>Priority</dt>
            <dd>{{ priorityLabel(item.priority) }}</dd>
          </div>
          <div>
            <dt>Rework rounds</dt>
            <dd class="num">
              {{ item.rework_rounds }}<span v-if="item.limits.max_rework_rounds" class="muted">
                of {{ item.limits.max_rework_rounds }}</span
              >
            </dd>
          </div>
          <div>
            <dt>Attempts</dt>
            <dd class="num">
              {{ item.attempts }}<span v-if="item.limits.max_attempts" class="muted">
                of {{ item.limits.max_attempts }}</span
              >
            </dd>
          </div>
          <div>
            <dt>Cost</dt>
            <dd class="num">{{ formatCost(item.usage.estimated_cost_usd) }}</dd>
          </div>
          <div>
            <dt>Tokens</dt>
            <dd class="num" :title="formatInt(totalTokens(item.usage))">
              {{ formatTokens(totalTokens(item.usage)) }}
            </dd>
          </div>
          <div>
            <dt>Session time</dt>
            <dd class="num">{{ formatDuration(item.usage.wall_seconds) }}</dd>
          </div>
          <div>
            <dt>Created</dt>
            <dd>{{ formatDateTime(item.created_at) }}</dd>
          </div>
        </dl>
      </section>

      <section v-if="cards.length > 0" class="stack" aria-labelledby="cards-heading">
        <h2 id="cards-heading">Cards</h2>
        <InboxCard
          v-for="card in cards"
          :key="card.id"
          :card="card"
          :link-work-item="false"
          @answered="refresh"
        />
      </section>

      <section v-if="item.feedback" class="card stack" aria-labelledby="feedback-heading">
        <h2 id="feedback-heading">Feedback for the next step</h2>
        <p class="prewrap">{{ item.feedback }}</p>
      </section>

      <section class="card stack" aria-labelledby="plan-heading">
        <h2 id="plan-heading">Plan</h2>
        <MarkdownText :source="item.body" />
        <details v-if="(item.planned_paths?.length ?? 0) + (item.generated_paths?.length ?? 0) > 0">
          <summary>Paths and limits</summary>
          <div class="stack">
            <div v-if="item.planned_paths?.length">
              <h3>Planned paths</h3>
              <pre class="codeblock">{{ item.planned_paths.join('\n') }}</pre>
            </div>
            <div v-if="item.generated_paths?.length">
              <h3>Generated paths</h3>
              <pre class="codeblock">{{ item.generated_paths.join('\n') }}</pre>
            </div>
            <dl class="facts">
              <div>
                <dt>Changed lines</dt>
                <dd class="num">{{ formatInt(item.limits.max_changed_lines) }}</dd>
              </div>
              <div>
                <dt>Context tokens</dt>
                <dd class="num">{{ formatInt(item.limits.max_context_tokens) }}</dd>
              </div>
              <div>
                <dt>Rework rounds</dt>
                <dd class="num">{{ item.limits.max_rework_rounds }}</dd>
              </div>
              <div>
                <dt>Attempts</dt>
                <dd class="num">{{ item.limits.max_attempts }}</dd>
              </div>
              <div>
                <dt>CI reruns</dt>
                <dd class="num">{{ item.limits.max_ci_reruns }}</dd>
              </div>
            </dl>
          </div>
        </details>
      </section>

      <section class="stack" aria-labelledby="timeline-heading">
        <h2 id="timeline-heading">Timeline</h2>
        <p v-if="timeline.length === 0" class="card muted">Nothing happened yet.</p>
        <ol v-else class="timeline">
          <li v-for="entry in timeline" :key="entry.key" :class="entry.kind">
            <template v-if="entry.kind === 'audit'">
              <div class="row">
                <time class="muted small num" :datetime="entry.at">{{ formatDateTime(entry.at) }}</time>
                <strong>{{ entry.audit.event }}</strong>
                <span v-if="entry.audit.sha" class="mono muted">{{ entry.audit.sha.slice(0, 10) }}</span>
              </div>
              <p v-if="entry.audit.reason" class="small prewrap">{{ entry.audit.reason }}</p>
            </template>

            <template v-else>
              <div class="row">
                <time class="muted small num" :datetime="entry.at">{{ formatDateTime(entry.at) }}</time>
                <strong>Run: {{ stepLabel(entry.run.step) }}</strong>
                <span class="badge" :class="runTone(entry.run.status)">{{
                  entry.run.status.replace('_', ' ')
                }}</span>
                <span v-if="entry.run.result.verdict" class="badge" :class="entry.run.result.verdict === 'approve' ? 'good' : 'warn'">
                  verdict: {{ entry.run.result.verdict }}
                </span>
              </div>
              <div class="meta">
                <span>{{ entry.run.device_name || entry.run.device_id || 'no device' }}</span>
                <span>{{ entry.run.model || 'default model' }}</span>
                <span class="num">{{
                  formatDuration(runSeconds(entry.run.started_at, entry.run.finished_at, entry.run.usage.wall_seconds))
                }}</span>
                <span class="num">{{ formatCost(entry.run.usage.estimated_cost_usd) }}</span>
                <span class="num">context {{ formatTokens(entry.run.context_tokens) }}</span>
              </div>
              <div class="meta num">
                <span>in {{ formatTokens(entry.run.usage.input_tokens) }}</span>
                <span>out {{ formatTokens(entry.run.usage.output_tokens) }}</span>
                <span>cache read {{ formatTokens(entry.run.usage.cache_read_tokens) }}</span>
                <span>cache write {{ formatTokens(entry.run.usage.cache_creation_tokens) }}</span>
              </div>
              <p v-if="entry.run.result.summary" class="prewrap">{{ entry.run.result.summary }}</p>
              <ul v-if="entry.run.result.findings?.length" class="findings">
                <li v-for="(finding, index) in entry.run.result.findings" :key="index" class="prewrap">
                  {{ finding }}
                </li>
              </ul>
              <p v-if="entry.run.result.question" class="prewrap">
                <strong>Asked:</strong> {{ entry.run.result.question }}
              </p>
              <p v-if="entry.run.error" class="run-error prewrap"><strong>Error:</strong> {{ entry.run.error }}</p>
            </template>
          </li>
        </ol>
      </section>
    </template>
  </div>
</template>

<style scoped>
.crumbs {
  margin-bottom: 2px;
}

.timeline {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 8px;
}

.timeline > li {
  display: grid;
  gap: 5px;
  padding: 8px 12px;
  border-left: 3px solid var(--border-strong);
  min-width: 0;
}

.timeline > li.run {
  background: var(--surface);
  border: 1px solid var(--border);
  border-left: 3px solid var(--accent);
  border-radius: 0 var(--radius) var(--radius) 0;
  padding: 10px 12px;
}

.findings {
  margin: 0;
  padding-left: 1.3em;
}

.run-error {
  color: var(--bad-text);
  background: var(--bad-bg);
  padding: 6px 10px;
  border-radius: 6px;
}
</style>
