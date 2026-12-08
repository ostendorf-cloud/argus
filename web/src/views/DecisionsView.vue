<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { ADR, ADRProposal, Decision, Repository } from '../api/types'
import AdrForm from '../components/AdrForm.vue'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import TabBar from '../components/TabBar.vue'
import { lp, t } from '../i18n'
import { adrNumber, adrStatusText, adrTone, draftFromDecision, emptyProposal } from '../lib/adr'
import {
  adrStatuses,
  decisionTabs,
  GLOBAL_SCOPE,
  hasActiveDecisionFilter,
  kindOfTab,
  parseDecisionFilters,
  toDecisionQuery,
  type DecisionFilters,
  type DecisionTab,
} from '../lib/decisionFilter'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { serverText } from '../lib/servertext'
import { reportError } from '../state'

const route = useRoute()
const router = useRouter()

// The filters live in the URL query, so a link and a reload keep them.
const filters = computed(() => parseDecisionFilters(route.query))
const tab = computed(() => filters.value.tab)

function update(patch: Partial<DecisionFilters>): void {
  void router.replace({ query: toDecisionQuery({ ...filters.value, ...patch }) })
}

function selectTab(id: string): void {
  const next = decisionTabs.find((entry) => entry === id)
  if (next) update({ tab: next })
}

// The text box keeps its own value and writes it to the URL after a pause.
const search = ref(filters.value.q)
let debounce: ReturnType<typeof setTimeout> | null = null

watch(
  () => filters.value.q,
  (value) => {
    if (value.trim() !== search.value.trim()) search.value = value
  },
)

function searchNow(): void {
  if (debounce) clearTimeout(debounce)
  debounce = null
  if (search.value !== filters.value.q) update({ q: search.value })
}

watch(search, () => {
  if (debounce) clearTimeout(debounce)
  debounce = setTimeout(searchNow, 300)
})

onBeforeUnmount(() => {
  if (debounce) clearTimeout(debounce)
})

const tabs = computed(() => [
  { id: 'adrs', label: t('decisions.tab.adrs') },
  { id: 'decisions', label: t('decisions.tab.decisions') },
  { id: 'approvals', label: t('decisions.tab.approvals') },
])

const decisions = ref<Decision[] | null>(null)
const adrs = ref<ADR[] | null>(null)
const repositories = ref<Repository[]>([])

async function load(): Promise<void> {
  const wanted = filters.value
  const stillWanted = (): boolean => JSON.stringify(wanted) === JSON.stringify(filters.value)
  try {
    const repos = await api.repositories()
    if (wanted.tab === 'adrs') {
      const found = await api.adrs({
        ...(wanted.repo === GLOBAL_SCOPE ? { scope: 'global' as const } : wanted.repo ? { repo: wanted.repo } : {}),
        ...(wanted.status ? { status: wanted.status } : {}),
        ...(wanted.q.trim() ? { q: wanted.q.trim() } : {}),
      })
      if (!stillWanted()) return
      adrs.value = found
    } else {
      const kind = kindOfTab(wanted.tab) ?? 'decision'
      const found = await api.decisions({ kind, repo: wanted.repo, q: wanted.q.trim() })
      if (!stillWanted()) return
      decisions.value = found
    }
    repositories.value = repos
  } catch (cause) {
    reportError(cause)
  }
}

usePolling(load)
// A list of another tab or filter is not shown while the new one loads.
watch(filters, () => {
  decisions.value = null
  adrs.value = null
  void load()
})

const filtered = computed(() => hasActiveDecisionFilter(filters.value))
const loaded = computed(() => (tab.value === 'adrs' ? adrs.value : decisions.value))

function clearFilters(): void {
  search.value = ''
  update({ repo: '', q: '', status: '' })
}

// ---- records -------------------------------------------------------------------------

const creating = ref(false)
const promoting = ref<string | null>(null)

function repositoryName(id: string): string {
  return repositories.value.find((repository) => repository.id === id)?.name ?? id
}

function scopeText(adr: ADR): string {
  return adr.scope === 'global' ? t('adr.scope.global') : adr.repository_name
}

function questionOf(decision: Decision): string {
  return serverText(decision.msg, decision.question)
}

function draftOf(decision: Decision): ADRProposal {
  return draftFromDecision(decision, questionOf(decision))
}

function onSaved(saved: ADR): void {
  creating.value = false
  promoting.value = null
  void router.push(lp(`/decisions/adrs/${saved.id}`))
}

function firstLine(text: string): string {
  return (text.split('\n').find((line) => line.trim() !== '') ?? '').trim()
}

const emptyText = computed(() => {
  switch (tab.value) {
    case 'adrs':
      return { title: t('decisions.emptyAdrsTitle'), hint: t('decisions.emptyAdrsHint') }
    case 'approvals':
      return { title: t('decisions.emptyApprovalsTitle'), hint: t('decisions.emptyApprovalsHint') }
    default:
      return { title: t('decisions.emptyTitle'), hint: t('decisions.emptyHint') }
  }
})

const descriptions: Record<DecisionTab, 'decisions.description.adrs' | 'decisions.description.decisions' | 'decisions.description.approvals'> = {
  adrs: 'decisions.description.adrs',
  decisions: 'decisions.description.decisions',
  approvals: 'decisions.description.approvals',
}
</script>

<template>
  <PageHeader :title="t('nav.decisions')" :description="t(descriptions[tab])" width="narrow">
    <template v-if="tab === 'adrs'" #actions>
      <button type="button" class="btn primary" data-test="adr-new" @click="creating = !creating">
        <AppIcon name="plus" :size="18" />
        {{ t('adr.new') }}
      </button>
    </template>
  </PageHeader>

  <div class="page narrow">
    <TabBar :tabs="tabs" :model-value="tab" :label="t('decisions.tabsLabel')" id-prefix="decisions" @update:model-value="selectTab" />

    <div
      :id="`decisions-panel-${tab}`"
      role="tabpanel"
      :aria-labelledby="`decisions-tab-${tab}`"
      class="stack panel"
    >
      <div class="filters" role="search">
        <div class="field grow">
          <label for="decision-q">{{ t('decisions.searchLabel') }}</label>
          <input id="decision-q" v-model="search" type="search" autocomplete="off" @keydown.enter.prevent="searchNow" />
        </div>
        <div class="field">
          <label for="decision-repo">{{ t('decisions.repositoryLabel') }}</label>
          <select
            id="decision-repo"
            :value="filters.repo"
            @change="update({ repo: ($event.target as HTMLSelectElement).value })"
          >
            <option value="">{{ t('decisions.anyRepository') }}</option>
            <option v-if="tab === 'adrs'" :value="GLOBAL_SCOPE">{{ t('adr.scope.global') }}</option>
            <option v-for="repository in repositories" :key="repository.id" :value="repository.id">
              {{ repository.name }}
            </option>
          </select>
        </div>
        <div v-if="tab === 'adrs'" class="field">
          <label for="decision-status">{{ t('adr.statusLabel') }}</label>
          <select
            id="decision-status"
            :value="filters.status"
            @change="update({ status: ($event.target as HTMLSelectElement).value as DecisionFilters['status'] })"
          >
            <option value="">{{ t('adr.anyStatus') }}</option>
            <option v-for="status in adrStatuses" :key="status" :value="status">{{ adrStatusText(status) }}</option>
          </select>
        </div>
        <button type="button" class="btn" data-test="clear-filters" :disabled="!filtered" @click="clearFilters">
          {{ t('decisions.clearFilters') }}
        </button>
      </div>

      <section v-if="creating && tab === 'adrs'" class="card stack" :aria-label="t('adr.new')">
        <h2>{{ t('adr.new') }}</h2>
        <AdrForm
          mode="create"
          :repositories="repositories"
          :initial="emptyProposal()"
          :repository-id="filters.repo === GLOBAL_SCOPE ? '' : filters.repo"
          id-prefix="adr-new"
          @saved="onSaved"
          @cancel="creating = false"
        />
      </section>

      <SkeletonList v-if="loaded === null" :rows="4" :label="t('decisions.loading')" />

      <EmptyState
        v-else-if="loaded.length === 0 && filtered"
        icon="decisions"
        :title="t('decisions.noMatchTitle')"
        :hint="t('decisions.noMatchHint')"
      >
        <button type="button" class="btn" @click="clearFilters">{{ t('decisions.clearFilters') }}</button>
      </EmptyState>

      <EmptyState v-else-if="loaded.length === 0" icon="decisions" :title="emptyText.title" :hint="emptyText.hint">
        <RouterLink v-if="tab !== 'adrs'" class="btn" :to="lp('/inbox')">{{ t('decisions.openInbox') }}</RouterLink>
      </EmptyState>

      <!-- Records -->
      <ul v-else-if="tab === 'adrs' && adrs" class="rows" data-test="adr-list">
        <li v-for="adr in adrs" :key="adr.id">
          <div class="meta">
            <span class="badge" :class="adrTone(adr.status)">{{ adrStatusText(adr.status) }}</span>
            <span>{{ scopeText(adr) }}</span>
            <time :datetime="adr.created_at">{{ formatDateTime(adr.created_at) }}</time>
          </div>
          <p class="title">
            <RouterLink :to="lp(`/decisions/adrs/${adr.id}`)">
              <span class="num">{{ adrNumber(adr.number) }}</span> {{ adr.title }}
            </RouterLink>
          </p>
          <p class="muted prewrap">{{ firstLine(adr.decision) }}</p>
        </li>
      </ul>

      <!-- Decisions and approvals -->
      <ul v-else-if="decisions" class="rows" :data-test="`${tab}-list`">
        <li v-for="decision in decisions" :key="decision.id">
          <div class="meta">
            <span>{{ decision.repository_name }}</span>
            <time :datetime="decision.decided_at">{{ formatDateTime(decision.decided_at) }}</time>
            <span v-if="decision.work_item_deleted" class="muted">{{ t('adr.sourceDeleted') }}</span>
            <RouterLink v-else-if="decision.work_item_id" :to="lp(`/work/${decision.work_item_id}`)">{{
              t('nav.workItem')
            }}</RouterLink>
            <RouterLink v-if="decision.adr_id" class="badge good" :to="lp(`/decisions/adrs/${decision.adr_id}`)">{{
              t('decisions.openAdr')
            }}</RouterLink>
          </div>
          <p class="prewrap question">{{ questionOf(decision) }}</p>
          <p class="prewrap answer">{{ decision.answer }}</p>
          <div v-if="tab === 'decisions' && !decision.adr_id">
            <button
              type="button"
              class="btn small"
              data-test="adr-promote"
              :aria-expanded="promoting === decision.id"
              @click="promoting = promoting === decision.id ? null : decision.id"
            >
              {{ t('decisions.promote') }}
            </button>
          </div>
          <div v-if="promoting === decision.id" class="stack promote" :aria-label="t('decisions.promote')">
            <h3>{{ t('decisions.promoteTitle', { repository: repositoryName(decision.repository_id) }) }}</h3>
            <AdrForm
              mode="promote"
              :repositories="repositories"
              :initial="draftOf(decision)"
              :repository-id="decision.repository_id"
              :decision-id="decision.id"
              :id-prefix="`adr-promote-${decision.id}`"
              @saved="onSaved"
              @cancel="promoting = null"
            />
          </div>
        </li>
      </ul>

      <p v-if="loaded && loaded.length >= (tab === 'adrs' ? 200 : 100)" class="muted small">
        {{ t(tab === 'adrs' ? 'decisions.capNoteAdrs' : 'decisions.capNote') }}
      </p>
    </div>
  </div>
</template>

<style scoped>
.filters {
  display: flex;
  flex-wrap: wrap;
  align-items: end;
  gap: var(--s3) var(--s4);
  margin-top: var(--s4);
}

.filters .field {
  flex: 0 1 180px;
}

.filters .field.grow {
  flex: 1 1 240px;
}

.panel {
  padding-top: var(--s2);
}

.question,
.title {
  font-weight: 600;
}

.answer {
  padding-left: var(--s3);
  border-left: 3px solid var(--border-strong);
}

.promote {
  padding: var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);
}
</style>
