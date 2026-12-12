<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, ApiError } from '../api/client'
import type { Card, WorkItemDetail } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import InboxCard from '../components/InboxCard.vue'
import LoadFailed from '../components/LoadFailed.vue'
import MarkdownText from '../components/MarkdownText.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import LearningsPanel from '../components/LearningsPanel.vue'
import PipelineLine from '../components/PipelineLine.vue'
import PlanGate from '../components/PlanGate.vue'
import SkeletonList from '../components/SkeletonList.vue'
import TabBar from '../components/TabBar.vue'
import { lp, t, tn } from '../i18n'
import { confirmation } from '../lib/confirm'
import {
  formatCost,
  formatDateTime,
  formatDuration,
  formatInt,
  formatTokens,
  shortCommit,
  totalTokens,
} from '../lib/format'
import { runModelLabel } from '../lib/model'
import { usePolling } from '../lib/poll'
import {
  isFinished,
  phaseTone,
  priorityLabel,
  runLabel,
  runTone,
  statusText,
  runStepLabel,
  verdictLabel,
} from '../lib/status'
import { eventLabel, serverText } from '../lib/servertext'
import { mergeTimeline } from '../lib/timeline'
import { reportError } from '../state'

const props = defineProps<{ id: string }>()
const router = useRouter()
const route = useRoute()

const item = ref<WorkItemDetail | null>(null)
const missing = ref(false)
const failed = ref(false)
const busy = ref(false)

async function load(): Promise<void> {
  const wanted = props.id
  try {
    const detail = await api.workItem(wanted)
    if (wanted !== props.id) return
    item.value = detail
    missing.value = false
    failed.value = false
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 404) missing.value = true
    else {
      failed.value = true
      reportError(cause)
    }
  }
}

function retry(): void {
  failed.value = false
  void load()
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
const children = computed(() => item.value?.children ?? [])
const dependencies = computed(() => item.value?.depends_on ?? [])
// An item that waits for its plan, or that was split, still holds the idea as its text.
const bodyHeading = computed(() => (item.value?.next_step === 'plan' ? t('workForm.idea') : t('workForm.plan')))
const openSlices = computed(() => children.value.filter((child) => !isFinished(child.phase)).length)

/** What a cancel does, one sentence per effect. Only the effects that apply to the item. */
function cancelEffects(current: WorkItemDetail): string[] {
  const effects = [t('workItem.cancelSession')]
  if (current.pr_number > 0) effects.push(t('workItem.cancelPullRequest', { number: current.pr_number }))
  if (current.branch !== '') effects.push(t('workItem.cancelBranch', { branch: current.branch }))
  if (current.card_reason !== '') effects.push(t('workItem.cancelCards'))
  if (openSlices.value > 0) effects.push(t('workItem.cancelSlices', { count: openSlices.value }))
  // An open slice has its own pull request and branch, and they go too.
  for (const child of children.value) {
    if (isFinished(child.phase)) continue
    if (child.pr_number > 0) {
      effects.push(t('workItem.cancelSlicePullRequest', { title: child.title, number: child.pr_number }))
    }
    if (child.branch !== '') effects.push(t('workItem.cancelSliceBranch', { title: child.title, branch: child.branch }))
  }
  if (current.children_total > 0 || current.parent_id !== '') effects.push(t('workItem.cancelWaiting'))
  return effects
}

// The question of each confirmation: a title, and one text that names every effect.
const cancelQuestion = computed(() => {
  const current = item.value
  if (!current) return null
  return {
    title: t('confirm.workCancel.title', { title: current.title }),
    message: [t('confirm.workCancel.text'), ...cancelEffects(current)].join('\n'),
    confirmLabel: t('confirm.workCancel.action'),
    destructive: true,
  }
})
const cancelDeleteQuestion = computed(() => {
  const current = item.value
  if (!current) return null
  return {
    title: t('confirm.workCancelDelete.title', { title: current.title }),
    message: [t('confirm.workCancelDelete.text'), ...cancelEffects(current), t('workItem.deleteEffects')].join('\n'),
    confirmLabel: t('confirm.workCancelDelete.action'),
    destructive: true,
  }
})
const deleteQuestion = computed(() =>
  item.value
    ? {
        title: t('confirm.workDelete.title', { title: item.value.title }),
        message: [t('confirm.workDelete.text'), t('workItem.deleteEffects')].join('\n'),
        confirmLabel: t('confirm.workDelete.action'),
        destructive: true,
      }
    : null,
)
const openCards = computed(() => cards.value.filter((card) => card.answered_at === null && card.withdrawn_at === null))
// The plan gate is decided in the plan tab. Every other open card is answered in the header.
const gateOpen = computed(() => openCards.value.some((card) => card.reason === 'plan_gate'))
const gateCards = computed(() => openCards.value.filter((card) => card.reason === 'plan_gate'))
const answerCards = computed(() => openCards.value.filter((card) => card.reason !== 'plan_gate'))
const closedCards = computed(() => cards.value.filter((card) => !openCards.value.includes(card)))
const runs = computed(() => item.value?.runs ?? [])

type TabId = 'overview' | 'plan' | 'runs' | 'history'

// A tab without content is not offered.
const tabs = computed<{ id: TabId; label: string }[]>(() => {
  const list: { id: TabId; label: string }[] = [{ id: 'overview', label: t('workItem.tabOverview') }]
  if (item.value?.plan) list.push({ id: 'plan', label: t('workItem.tabPlan') })
  if (runs.value.length > 0) list.push({ id: 'runs', label: t('workItem.tabRuns') })
  list.push({ id: 'history', label: t('workItem.tabHistory') })
  return list
})

// The tab lives in the URL as ?tab=. A missing or unknown value, or a tab that is not offered,
// falls back to the default: the plan while the gate is open, else the overview.
const defaultTab = computed<TabId>(() => (gateOpen.value && item.value?.plan ? 'plan' : 'overview'))
const activeTab = computed<TabId>(() => {
  const wanted = Array.isArray(route.query.tab) ? route.query.tab[0] : route.query.tab
  return tabs.value.find((tab) => tab.id === wanted)?.id ?? defaultTab.value
})

function selectTab(id: string): void {
  void router.replace({ query: { ...route.query, tab: id } })
}

const finished = computed(() => (item.value ? isFinished(item.value.phase) : true))
const title = computed(() => item.value?.title ?? (missing.value ? t('workItem.missingTitle') : t('nav.workItem')))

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

/** Takes one repository out of the references the owner named for the plan. */
async function removePlanReference(repository: string): Promise<void> {
  const current = item.value
  if (!current) return
  const keep = (current.plan_references ?? [])
    .filter((reference) => reference.source === 'owner' && reference.repository !== repository)
    .map((reference) => ({ repository: reference.repository, why: reference.why }))
  busy.value = true
  try {
    item.value = await api.putPlanReferences(props.id, keep)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function cancel(): Promise<void> {
  if (!item.value) return
  if (!cancelQuestion.value || !(await confirmation.ask(cancelQuestion.value))) return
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

/** Deletes a finished item, or with cancelFirst an open one once its cleanup is done. */
async function remove(cancelFirst: boolean): Promise<void> {
  if (!item.value) return
  // A cleanup that gave up leaves something at GitHub. The dialog shows it before a forced delete.
  if (!cancelFirst && item.value.cleanup_failed) {
    forceOpen.value = true
    return
  }
  const question = cancelFirst ? cancelDeleteQuestion.value : deleteQuestion.value
  if (!question || !(await confirmation.ask(question))) return
  busy.value = true
  try {
    await api.deleteWorkItem(props.id, { cancelFirst })
    await router.push(lp('/work'))
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

const forceOpen = ref(false)
const pullRequestUrl = computed(() => item.value?.pr_url ?? '')
const branchUrl = computed(() =>
  item.value && item.value.branch !== ''
    ? `https://github.com/${item.value.repository_name}/tree/${item.value.branch}`
    : '',
)

/** Deletes a work item whose cleanup failed, after the dialog named what stays at GitHub. */
async function removeAnyway(): Promise<void> {
  busy.value = true
  try {
    await api.deleteWorkItem(props.id, { force: true })
    forceOpen.value = false
    await router.push(lp('/work'))
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function retryCleanup(): Promise<void> {
  busy.value = true
  try {
    await api.retryCleanup(props.id)
    await refresh()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <PageHeader :title="title" keep-title>
    <template #above>
      <p class="crumbs small">
        <RouterLink :to="lp('/work')">{{ t('nav.work') }}</RouterLink>
        <span v-if="item" class="muted"> / {{ item.repository_name }}</span>
        <template v-if="item?.parent">
          <span class="muted"> / {{ t('workItem.sliceOf') }} </span>
          <RouterLink :to="lp(`/work/${item.parent.id}`)">{{ item.parent.title }}</RouterLink>
        </template>
      </p>
    </template>
    <template v-if="item && !item.delete_requested" #actions>
      <template v-if="!finished">
        <button type="button" class="btn" :disabled="busy" @click="setPaused(!item.paused)">
          <AppIcon :name="item.paused ? 'play' : 'pause'" :size="18" />
          {{ item.paused ? t('action.resume') : t('action.pause') }}
        </button>
        <button type="button" class="btn danger" :disabled="busy" data-test="cancel" @click="cancel">
          {{ t('workItem.cancel') }}
        </button>
        <button type="button" class="btn danger" :disabled="busy" data-test="cancel-delete" @click="remove(true)">
          {{ t('workItem.cancelAndDelete') }}
        </button>
      </template>
      <button
        v-else
        type="button"
        class="btn danger"
        :disabled="busy || item.cleanup_pending"
        :title="item.cleanup_pending ? t('workItem.deleteWaits') : undefined"
        data-test="delete"
        @click="remove(false)"
      >
        {{ t('workItem.delete') }}
      </button>
    </template>
  </PageHeader>

  <div class="page">
    <EmptyState v-if="missing" icon="work" :title="t('workItem.missingTitle')" :hint="t('workItem.missingHint')">
      <RouterLink class="btn" :to="lp('/work')">{{ t('workItem.backToWork') }}</RouterLink>
    </EmptyState>
    <LoadFailed v-else-if="item === null && failed" @retry="retry" />
    <SkeletonList v-else-if="item === null" :rows="5" :label="t('workItem.loading')" />

    <template v-else>
      <section v-if="item.cleanup_failed" class="card stack" data-test="cleanup-failed" :aria-label="t('workItem.cleanupFailed')">
        <h2>{{ t('workItem.cleanupFailed') }}</h2>
        <p>{{ t('workItem.cleanupFailedText') }}</p>
        <ul class="stack tight">
          <li v-if="pullRequestUrl">
            <a :href="pullRequestUrl" target="_blank" rel="noopener noreferrer">{{
              t('workItem.leftoverPullRequest', { number: item.pr_number })
            }}</a>
          </li>
          <li v-if="branchUrl">
            <a :href="branchUrl" target="_blank" rel="noopener noreferrer">{{
              t('workItem.leftoverBranch', { branch: item.branch })
            }}</a>
          </li>
        </ul>
        <div class="row">
          <button type="button" class="btn" :disabled="busy" data-test="retry-cleanup" @click="retryCleanup">
            {{ t('workItem.retryCleanup') }}
          </button>
        </div>
      </section>

      <section class="card stack" :aria-label="t('workItem.status')" data-test="item-header">
        <div class="row">
          <span class="badge" :class="phaseTone(item.phase)">{{ statusText(item) }}</span>
          <span v-if="item.paused" class="badge warn">{{ t('state.paused') }}</span>
          <span v-if="item.delete_requested" class="badge warn" data-test="deleting">{{ t('workItem.deleting') }}</span>
          <span v-else-if="item.cleanup_pending" class="badge warn" data-test="cleaning-up">{{ t('workItem.cleaningUp') }}</span>
          <span class="muted small">{{ item.repository_name }}</span>
          <a v-if="item.pr_url" class="small" :href="item.pr_url" target="_blank" rel="noopener noreferrer"
            >#{{ item.pr_number }}</a
          >
        </div>
        <p v-if="item.intake" class="muted small" data-test="item-intake">
          {{ t('workItem.intakeOrigin', { source: item.intake.source_name, id: item.intake.external_id }) }}
          <a
            v-if="/^https?:\/\//i.test(item.intake.link)"
            :href="item.intake.link"
            target="_blank"
            rel="noopener noreferrer"
            >{{ t('intake.openOriginal') }}</a
          >
        </p>
        <p v-if="item.pipeline" class="muted small" data-test="item-pipeline" :title="item.pipeline_description">
          {{ t('workItem.pipelineName', { name: item.pipeline }) }}
        </p>
        <PipelineLine :item="item" :runs="runs" :steps="item.pipeline_steps" :checks="item.refinement_steps" />
        <div v-if="gateOpen && item.plan" class="row call" data-test="plan-call">
          <strong>{{ t('workItem.waitingForYou') }}</strong>
          <button type="button" class="btn primary small" data-test="open-plan" @click="selectTab('plan')">
            {{ t('workItem.openPlan') }}
          </button>
        </div>
        <!-- A plan gate card without a plan: the owner still sees what the card says. -->
        <div v-else-if="gateOpen" class="stack call" role="alert" data-test="plan-missing">
          <strong>{{ t('workItem.waitingForYou') }}</strong>
          <p>{{ t('workItem.planMissing') }}</p>
          <p v-for="card in gateCards" :key="card.id" class="prewrap">{{ serverText(card.msg, card.question) }}</p>
        </div>
      </section>

      <InboxCard v-for="card in answerCards" :key="card.id" :card="card" :link-work-item="false" @answered="refresh" />

      <!-- A skipped step shows in the timeline only. The other states have a card of their own. -->
      <LearningsPanel v-if="item.learning && item.learning.state !== 'skipped'" :item="item" @changed="refresh" />

      <TabBar :tabs="tabs" :model-value="activeTab" :label="t('workItem.tabs')" id-prefix="item" @update:model-value="selectTab" />

      <div
        :id="`item-panel-${activeTab}`"
        class="panel stack"
        role="tabpanel"
        tabindex="0"
        :aria-labelledby="`item-tab-${activeTab}`"
        :data-panel="activeTab"
      >
      <template v-if="activeTab === 'overview'">
      <section class="card stack" :aria-label="t('workItem.tabOverview')">
        <dl class="facts">
          <div>
            <dt>{{ t('work.colPullRequest') }}</dt>
            <dd>
              <a v-if="item.pr_url" :href="item.pr_url" target="_blank" rel="noopener noreferrer"
                >#{{ item.pr_number }}</a
              >
              <template v-else>{{ t('work.noPullRequest') }}</template>
            </dd>
          </div>
          <div>
            <dt>{{ t('workItem.branch') }}</dt>
            <dd class="mono">
              {{ item.branch || (item.commit_type && item.branch_slug ? `${item.commit_type}/${item.branch_slug}` : '-') }}
            </dd>
          </div>
          <div v-if="item.commit_type">
            <dt>{{ t('workForm.commitType') }}</dt>
            <dd class="mono" data-test="commit-type">{{ item.commit_type }}</dd>
          </div>
          <div>
            <dt>{{ t('workItem.headCommit') }}</dt>
            <dd class="mono">{{ item.head_sha ? item.head_sha.slice(0, 10) : '-' }}</dd>
          </div>
          <div>
            <dt>{{ t('workForm.priority') }}</dt>
            <dd>{{ priorityLabel(item.priority) }}</dd>
          </div>
          <div>
            <dt>{{ t('work.colReworkLong') }}</dt>
            <dd class="num">
              {{
                item.limits.max_rework_rounds
                  ? t('workItem.countOf', { count: item.rework_rounds, max: item.limits.max_rework_rounds })
                  : item.rework_rounds
              }}
            </dd>
          </div>
          <div>
            <dt>{{ t('limit.attempts') }}</dt>
            <dd class="num">
              {{
                item.limits.max_attempts
                  ? t('workItem.countOf', { count: item.attempts, max: item.limits.max_attempts })
                  : item.attempts
              }}
            </dd>
          </div>
          <div>
            <dt>{{ t('work.colCost') }}</dt>
            <dd class="num">{{ formatCost(item.usage) }}</dd>
          </div>
          <div>
            <dt>{{ t('work.colTokens') }}</dt>
            <dd class="num" :title="formatInt(totalTokens(item.usage))">
              {{ formatTokens(totalTokens(item.usage)) }}
            </dd>
          </div>
          <div>
            <dt>{{ t('usage.sessionTime') }}</dt>
            <dd class="num">{{ formatDuration(item.usage.wall_seconds) }}</dd>
          </div>
          <div>
            <dt>{{ t('work.colCreated') }}</dt>
            <dd>{{ formatDateTime(item.created_at) }}</dd>
          </div>
        </dl>
      </section>

      <section v-if="item.feedback" class="card stack" aria-labelledby="feedback-heading">
        <h2 id="feedback-heading">{{ t('workItem.feedback') }}</h2>
        <p class="prewrap">{{ item.feedback }}</p>
      </section>

      <section v-if="item.parent" class="stack section" aria-labelledby="parent-heading">
        <h2 id="parent-heading" class="section-title">{{ t('workItem.sliceOf') }}</h2>
        <ul class="rows card links" data-test="parent">
          <li class="row spread">
            <RouterLink :to="lp(`/work/${item.parent.id}`)">{{ item.parent.title }}</RouterLink>
            <span class="badge" :class="phaseTone(item.parent.phase)">{{ statusText({ phase: item.parent.phase, next_step: '', card_reason: '' }) }}</span>
          </li>
        </ul>
      </section>

      <section v-if="children.length > 0" class="stack section" aria-labelledby="slices-heading">
        <h2 id="slices-heading" class="section-title">{{ t('workItem.slices') }}</h2>
        <ul class="rows card links" data-test="slices">
          <li v-for="child in children" :key="child.id" class="row spread">
            <RouterLink :to="lp(`/work/${child.id}`)">{{ child.title }}</RouterLink>
            <span class="row">
              <code v-if="child.pipeline" class="badge neutral" data-test="slice-pipeline" :title="t('workItem.pipeline')">{{ child.pipeline }}</code>
              <span class="badge" :class="phaseTone(child.phase)">{{ statusText(child) }}</span>
            </span>
          </li>
        </ul>
      </section>

      <section v-if="dependencies.length > 0" class="stack section" aria-labelledby="depends-heading">
        <h2 id="depends-heading" class="section-title">{{ t('workItem.dependsOn') }}</h2>
        <ul class="rows card links" data-test="depends-on">
          <li v-for="other in dependencies" :key="other.id" class="row spread">
            <RouterLink :to="lp(`/work/${other.id}`)">{{ other.title }}</RouterLink>
            <span class="badge" :class="phaseTone(other.phase)">{{ statusText({ phase: other.phase, next_step: '', card_reason: '' }) }}</span>
          </li>
        </ul>
      </section>

      <section class="card stack" aria-labelledby="plan-heading">
        <h2 id="plan-heading">{{ bodyHeading }}</h2>
        <!-- The summary of the slice is for the owner. The text below goes to GitHub. -->
        <template v-if="item.summary">
          <p class="prewrap" data-test="item-summary">{{ item.summary }}</p>
          <p class="muted small">{{ t('plan.githubNote') }}</p>
        </template>
        <MarkdownText v-if="item.body.trim() !== ''" :source="item.body" />
        <p v-else class="muted">{{ t('workItem.noIdeaText') }}</p>
        <div v-if="(item.skills?.length ?? 0) > 0" class="stack tight" data-test="item-skills">
          <h3>{{ t('workItem.skills') }}</h3>
          <div class="row">
            <code v-for="name in item.skills" :key="name" class="badge neutral">{{ name }}</code>
          </div>
        </div>
        <div v-if="(item.references?.length ?? 0) > 0" class="stack tight" data-test="item-references">
          <h3>{{ t('workItem.references') }}</h3>
          <p v-for="reference in item.references" :key="reference.repository">
            <code>{{ reference.repository }}</code>
            <span class="muted small"> · {{ reference.why }}</span>
          </p>
        </div>
        <!-- The repositories the plan session reads, named by the owner or picked from earlier work. -->
        <div v-if="(item.plan_references?.length ?? 0) > 0" class="stack tight" data-test="plan-references">
          <h3>{{ t('workItem.planReferences') }}</h3>
          <p class="muted small">{{ t('workItem.planReferencesHint') }}</p>
          <p v-for="reference in item.plan_references" :key="reference.repository" class="row">
            <code>{{ reference.repository }}</code>
            <span class="badge neutral" data-test="plan-reference-source">
              {{ reference.source === 'earlier' ? t('workItem.planReferenceEarlier') : t('workItem.planReferenceOwner') }}
            </span>
            <span class="muted small">{{ reference.why }}</span>
            <button
              v-if="item.plan_references_editable && reference.source === 'owner'"
              type="button"
              class="btn small"
              data-test="plan-reference-remove"
              :disabled="busy"
              @click="removePlanReference(reference.repository)"
            >
              {{ t('workItem.planReferenceRemove') }}
            </button>
          </p>
        </div>
        <details v-if="(item.planned_paths?.length ?? 0) + (item.generated_paths?.length ?? 0) > 0">
          <summary>{{ t('workItem.pathsAndLimits') }}</summary>
          <div class="stack">
            <div v-if="item.planned_paths?.length" class="stack tight">
              <h3>{{ t('workForm.plannedPaths') }}</h3>
              <pre class="codeblock">{{ item.planned_paths.join('\n') }}</pre>
            </div>
            <div v-if="item.generated_paths?.length" class="stack tight">
              <h3>{{ t('workForm.generatedPaths') }}</h3>
              <pre class="codeblock">{{ item.generated_paths.join('\n') }}</pre>
            </div>
            <dl class="facts">
              <div>
                <dt>{{ t('limit.changedLines') }}</dt>
                <dd class="num">{{ formatInt(item.limits.max_changed_lines) }}</dd>
              </div>
              <div>
                <dt>{{ t('limit.contextTokens') }}</dt>
                <dd class="num">{{ formatInt(item.limits.max_context_tokens) }}</dd>
              </div>
              <div>
                <dt>{{ t('limit.reworkRounds') }}</dt>
                <dd class="num">{{ item.limits.max_rework_rounds }}</dd>
              </div>
              <div>
                <dt>{{ t('limit.attempts') }}</dt>
                <dd class="num">{{ item.limits.max_attempts }}</dd>
              </div>
              <div>
                <dt>{{ t('limit.ciReruns') }}</dt>
                <dd class="num">{{ item.limits.max_ci_reruns }}</dd>
              </div>
              <div>
                <dt>{{ t('limit.planRounds') }}</dt>
                <dd class="num">{{ item.limits.max_plan_rounds }}</dd>
              </div>
            </dl>
          </div>
        </details>
      </section>
      </template>

      <!-- Hidden, not removed, so that an edit of the plan survives a switch of the tab. -->
      <PlanGate v-if="item.plan" v-show="activeTab === 'plan'" :item="item" @changed="refresh" />

      <section v-if="activeTab === 'runs'" class="card stack" aria-labelledby="runs-heading" data-test="runs">
        <h2 id="runs-heading">{{ t('workItem.tabRuns') }}</h2>
        <div class="scroll scroll-hint">
          <table class="data">
            <thead>
              <tr>
                <th scope="col">{{ t('workItem.colRun') }}</th>
                <th scope="col">{{ t('work.colStatus') }}</th>
                <th scope="col">{{ t('workItem.colDevice') }}</th>
                <th scope="col">{{ t('workItem.colModel') }}</th>
                <th scope="col" class="right">{{ t('workItem.colDuration') }}</th>
                <th scope="col" class="right">{{ t('work.colTokens') }}</th>
                <th scope="col" class="right">{{ t('work.colCost') }}</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="run in runs" :key="run.id">
                <th scope="row">
                  {{ runStepLabel(run) }}
                  <span v-if="run.step_id" class="sub muted small mono" data-test="run-step-id">{{ run.step_id }}</span>
                  <span class="sub muted small num">{{ formatDateTime(run.started_at) }}</span>
                  <span
                    v-if="run.config_commit"
                    class="sub muted small mono"
                    :title="run.config_commit"
                    data-test="run-config-commit"
                  >
                    {{ t('run.configCommit', { commit: shortCommit(run.config_commit) }) }}
                  </span>
                </th>
                <td>
                  <span class="badge" :class="runTone(run.status)">{{ runLabel(run.status) }}</span>
                </td>
                <td>{{ run.device_name || run.device_id || t('workItem.noDevice') }}</td>
                <td>{{ runModelLabel(run) }}</td>
                <td class="right num nowrap">
                  {{ formatDuration(runSeconds(run.started_at, run.finished_at, run.usage.wall_seconds)) }}
                </td>
                <td class="right num nowrap" :title="tn('count.tokens', totalTokens(run.usage))">
                  {{ formatTokens(totalTokens(run.usage)) }}
                </td>
                <td class="right num nowrap">{{ formatCost(run.usage) }}</td>
              </tr>
            </tbody>
            <tfoot>
              <tr>
                <th scope="row">{{ t('workItem.runsTotal') }}</th>
                <td colspan="3">{{ tn('count.runs', runs.length) }}</td>
                <td class="right num nowrap">{{ formatDuration(item.usage.wall_seconds) }}</td>
                <td class="right num nowrap">{{ formatTokens(totalTokens(item.usage)) }}</td>
                <td class="right num nowrap">{{ formatCost(item.usage) }}</td>
              </tr>
            </tfoot>
          </table>
        </div>
      </section>

      <template v-else-if="activeTab === 'history'">
      <section v-if="closedCards.length > 0" class="stack section" aria-labelledby="cards-heading">
        <h2 id="cards-heading" class="section-title">{{ t('workItem.decisions') }}</h2>
        <InboxCard v-for="card in closedCards" :key="card.id" :card="card" :link-work-item="false" />
      </section>

      <section class="stack section" aria-labelledby="timeline-heading">
        <h2 id="timeline-heading" class="section-title">{{ t('workItem.timeline') }}</h2>
        <p v-if="timeline.length === 0" class="card muted">{{ t('workItem.timelineEmpty') }}</p>
        <ol v-else class="timeline">
          <li v-for="entry in timeline" :key="entry.key" :class="entry.kind">
            <!-- The event and the reason of an audit entry come from the server. The reason is a
                 message the app renders in its language, else the stored English text. -->
            <template v-if="entry.kind === 'audit'">
              <div class="row">
                <time class="muted small num" :datetime="entry.at">{{ formatDateTime(entry.at) }}</time>
                <strong>{{ eventLabel(entry.audit.event) }}</strong>
                <span v-if="entry.audit.sha" class="mono muted">{{ entry.audit.sha.slice(0, 10) }}</span>
              </div>
              <p v-if="entry.audit.msg || entry.audit.reason" class="small prewrap" data-test="audit-reason">
                {{ serverText(entry.audit.msg, entry.audit.reason) }}
              </p>
            </template>

            <template v-else>
              <div class="row">
                <time class="muted small num" :datetime="entry.at">{{ formatDateTime(entry.at) }}</time>
                <strong>{{ t('workItem.runOf', { step: runStepLabel(entry.run) }) }}</strong>
                <span class="badge" :class="runTone(entry.run.status)">{{ runLabel(entry.run.status) }}</span>
                <span
                  v-if="entry.run.result.verdict"
                  class="badge"
                  :class="entry.run.result.verdict === 'approve' ? 'good' : 'warn'"
                >
                  {{ t('workItem.verdict', { verdict: verdictLabel(entry.run.result.verdict) }) }}
                </span>
              </div>
              <div class="meta">
                <span>{{ entry.run.device_name || entry.run.device_id || t('workItem.noDevice') }}</span>
                <span>{{ runModelLabel(entry.run) }}</span>
                <span v-if="entry.run.config_commit" class="mono" :title="entry.run.config_commit">{{
                  t('run.configCommit', { commit: shortCommit(entry.run.config_commit) })
                }}</span>
                <span class="num">{{
                  formatDuration(runSeconds(entry.run.started_at, entry.run.finished_at, entry.run.usage.wall_seconds))
                }}</span>
                <span class="num">{{ formatCost(entry.run.usage) }}</span>
                <span class="num">{{ t('workItem.context', { tokens: formatTokens(entry.run.context_tokens) }) }}</span>
              </div>
              <div class="meta num">
                <span>{{ t('usage.input') }} {{ formatTokens(entry.run.usage.input_tokens) }}</span>
                <span>{{ t('usage.output') }} {{ formatTokens(entry.run.usage.output_tokens) }}</span>
                <span>{{ t('usage.cacheRead') }} {{ formatTokens(entry.run.usage.cache_read_tokens) }}</span>
                <span>{{ t('usage.cacheCreation') }} {{ formatTokens(entry.run.usage.cache_creation_tokens) }}</span>
              </div>
              <p v-if="entry.run.result.summary" class="prewrap">{{ entry.run.result.summary }}</p>
              <ul v-if="entry.run.result.findings?.length" class="findings">
                <li v-for="(finding, index) in entry.run.result.findings" :key="index" class="prewrap">
                  {{ finding }}
                </li>
              </ul>
              <p v-if="entry.run.result.question" class="prewrap">
                <strong>{{ t('workItem.asked') }}</strong> {{ entry.run.result.question }}
              </p>
              <p v-if="entry.run.error" class="run-error prewrap">
                <strong>{{ t('error.prefix') }}</strong> {{ entry.run.error }}
              </p>
            </template>
          </li>
        </ol>
      </section>
      </template>
      </div>
    </template>
  </div>

  <ModalDialog :open="forceOpen" :label="t('workItem.forceTitle')" @close="forceOpen = false">
    <div v-if="item" class="stack" data-test="force-dialog">
      <p>{{ t('workItem.forceText', { title: item.title }) }}</p>
      <ul class="stack tight">
        <li v-if="pullRequestUrl">
          <a :href="pullRequestUrl" target="_blank" rel="noopener noreferrer">{{
            t('workItem.leftoverPullRequest', { number: item.pr_number })
          }}</a>
        </li>
        <li v-if="branchUrl">
          <a :href="branchUrl" target="_blank" rel="noopener noreferrer">{{
            t('workItem.leftoverBranch', { branch: item.branch })
          }}</a>
        </li>
      </ul>
      <p>{{ t('workItem.deleteEffects') }}</p>
      <div class="row">
        <button type="button" class="btn" :disabled="busy" @click="forceOpen = false">{{ t('action.cancel') }}</button>
        <button type="button" class="btn danger" :disabled="busy" data-test="force-delete" @click="removeAnyway">
          {{ t('workItem.deleteAnyway') }}
        </button>
      </div>
    </div>
  </ModalDialog>
</template>

<style scoped>
.crumbs {
  margin-bottom: 2px;
}

.call {
  justify-content: space-between;
  padding: var(--s3) var(--s4);
  border-radius: var(--radius-sm);
  background: var(--warn-bg);
  color: var(--warn-text);
}

.panel {
  min-width: 0;
}

.scroll {
  overflow-x: auto;
}

.links {
  list-style: none;
  margin: 0;
  display: grid;
  gap: var(--s3);
}

.tight {
  gap: var(--s2);
}

.timeline {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s3);
}

.timeline > li {
  display: grid;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  border-left: 3px solid var(--border-strong);
  min-width: 0;
}

.timeline > li.run {
  background: var(--surface);
  border: 1px solid var(--border);
  border-left: 3px solid var(--accent);
  border-radius: 0 var(--radius) var(--radius) 0;
  padding: var(--s4) var(--s5);
}

.findings {
  margin: 0;
  padding-left: 1.3em;
}

.run-error {
  color: var(--bad-text);
  background: var(--bad-bg);
  padding: var(--s2) var(--s3);
  border-radius: var(--radius-sm);
}
</style>
