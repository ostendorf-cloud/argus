<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type ListState } from '../api/client'
import type { Repository, WorkItem } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineLine from '../components/PipelineLine.vue'
import SkeletonList from '../components/SkeletonList.vue'
import WorkItemForm from '../components/WorkItemForm.vue'
import { lp, t, tn } from '../i18n'
import { formatCost, formatDateTime, formatRelative, totalTokens } from '../lib/format'
import { usePolling } from '../lib/poll'
import { commitTypes } from '../lib/branch'
import { phaseTone, priorityLabel, statusText } from '../lib/status'
import {
  applyFilters,
  emptyFilters,
  hasActiveFilter,
  hasOpenProposals,
  parseFilters,
  patchFilters,
  sortKeys,
  stateGroups,
  toQuery,
  type WorkFilters,
} from '../lib/workFilter'
import { reportError } from '../state'

const route = useRoute()
const router = useRouter()

// The filters live in the URL query, so a link and a reload keep them.
const filters = computed(() => parseFilters(route.query))
const state = computed<ListState>(() => (filters.value.all ? 'all' : 'open'))

function update(patch: Partial<WorkFilters>): void {
  void router.replace({ query: toQuery(patchFilters(filters.value, patch)) })
}

function clearFilters(): void {
  const keep = filters.value
  void router.replace({ query: toQuery({ ...emptyFilters(), all: keep.all, sort: keep.sort }) })
}

// The text box keeps its own value, so typing does not wait for the route.
const search = ref(filters.value.q)
watch(
  () => filters.value.q,
  (value) => {
    if (value.trim() !== search.value.trim()) search.value = value
  },
)

const items = ref<WorkItem[] | null>(null)
const failed = ref(false)
const repositories = ref<Repository[]>([])
const formOpen = ref(false)

// A link such as the one of the concept page opens the form with a repository and a title. The
// query is read once and then removed, so a reload does not open the form again.
const prefill = ref<{ repository_id: string; title: string } | null>(null)
if (route.query.new === '1') {
  const text = (value: unknown): string => (typeof value === 'string' ? value : '')
  prefill.value = { repository_id: text(route.query.repository), title: text(route.query.title) }
  formOpen.value = true
  void router.replace({ query: {} })
}

async function load(): Promise<void> {
  const wanted = state.value
  try {
    const [list, repos] = await Promise.all([api.workItems(wanted), api.repositories()])
    if (wanted !== state.value) return
    items.value = list
    repositories.value = repos
    failed.value = false
  } catch (cause) {
    failed.value = true
    reportError(cause)
  }
}

const refresh = usePolling(load)

function retry(): void {
  failed.value = false
  void load()
}
watch(state, () => void load())

const shown = computed(() => (items.value ? applyFilters(items.value, filters.value) : []))
const filtered = computed(() => hasActiveFilter(filters.value))

// Only repositories and types that have items are offered. A value from the link that is not
// in the list stays selectable, so the select never shows a blank for a set filter.
const repositoryOptions = computed(() => {
  const byId = new Map<string, string>()
  for (const item of items.value ?? []) byId.set(item.repository_id, item.repository_name)
  if (filters.value.repo && !byId.has(filters.value.repo)) byId.set(filters.value.repo, filters.value.repo)
  return [...byId].map(([id, name]) => ({ id, name })).sort((a, b) => a.name.localeCompare(b.name))
})

const typeOptions = computed(() => {
  const present = new Set((items.value ?? []).map((item) => item.commit_type))
  if (filters.value.type) present.add(filters.value.type)
  const known: string[] = commitTypes.filter((type) => present.has(type))
  const other = [...present].filter((type) => type !== '' && !known.includes(type)).sort()
  return [...known, ...other]
})

// A slice names its parent. The parent is in the list while it is open. A finished one may
// be missing from the open list, and then three dots stand in for its title.
function parentTitle(id: string): string {
  return items.value?.find((candidate) => candidate.id === id)?.title ?? '...'
}

function onCreated(): void {
  formOpen.value = false
  void refresh()
}
</script>

<template>
  <PageHeader :title="t('nav.work')" :description="t('work.description')" width="wide">
    <template #actions>
      <button type="button" class="btn primary" data-test="add-work-item" @click="formOpen = true">
        <AppIcon name="plus" :size="18" />
        {{ t('work.add') }}
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <div class="toolbar">
      <div class="segmented" role="group" :aria-label="t('work.filterLabel')">
        <button type="button" :aria-pressed="state === 'open'" @click="update({ all: false })">
          {{ t('work.filterOpen') }}
        </button>
        <button type="button" :aria-pressed="state === 'all'" @click="update({ all: true })">
          {{ t('work.filterAll') }}
        </button>
      </div>
      <p v-if="items" class="muted small num" data-test="count" aria-live="polite">
        {{ filtered ? t('work.countShown', { shown: shown.length, total: items.length }) : tn('count.workItems', items.length) }}
      </p>
    </div>

    <div v-if="items && items.length > 0" class="filters" role="search" :aria-label="t('work.filtersLabel')">
      <div class="field grow">
        <label for="wf-q">{{ t('work.searchLabel') }}</label>
        <input
          id="wf-q"
          v-model="search"
          type="search"
          autocomplete="off"
          :placeholder="t('work.searchPlaceholder')"
          @input="update({ q: search })"
        />
      </div>
      <div class="field">
        <label for="wf-repo">{{ t('work.repositoryLabel') }}</label>
        <select id="wf-repo" :value="filters.repo" @change="update({ repo: ($event.target as HTMLSelectElement).value })">
          <option value="">{{ t('work.anyRepository') }}</option>
          <option v-for="repository in repositoryOptions" :key="repository.id" :value="repository.id">
            {{ repository.name }}
          </option>
        </select>
      </div>
      <div class="field">
        <label for="wf-state">{{ t('work.stateLabel') }}</label>
        <select
          id="wf-state"
          :value="filters.state"
          @change="update({ state: ($event.target as HTMLSelectElement).value as WorkFilters['state'] })"
        >
          <option value="">{{ t('work.anyState') }}</option>
          <option v-for="group in stateGroups" :key="group" :value="group">{{ t(`work.state.${group}`) }}</option>
        </select>
      </div>
      <div class="field">
        <label for="wf-type">{{ t('work.typeLabel') }}</label>
        <select id="wf-type" :value="filters.type" @change="update({ type: ($event.target as HTMLSelectElement).value })">
          <option value="">{{ t('work.anyType') }}</option>
          <option v-for="type in typeOptions" :key="type" :value="type">{{ type }}</option>
        </select>
      </div>
      <div class="field">
        <label for="wf-sort">{{ t('work.sortLabel') }}</label>
        <select
          id="wf-sort"
          :value="filters.sort"
          @change="update({ sort: ($event.target as HTMLSelectElement).value as WorkFilters['sort'] })"
        >
          <option v-for="key in sortKeys" :key="key" :value="key">{{ t(`work.sort.${key}`) }}</option>
        </select>
      </div>
      <label class="check-label">
        <input type="checkbox" :checked="filters.top" @change="update({ top: ($event.target as HTMLInputElement).checked })" />
        {{ t('work.topOnly') }}
      </label>
      <button type="button" class="btn" data-test="clear-filters" :disabled="!filtered" @click="clearFilters">
        {{ t('work.clearFilters') }}
      </button>
    </div>

    <LoadFailed v-if="items === null && failed" @retry="retry" />
    <SkeletonList v-else-if="items === null" :rows="6" :label="t('work.loading')" />

    <EmptyState
      v-else-if="items.length === 0"
      icon="work"
      :title="state === 'open' ? t('work.emptyOpenTitle') : t('work.emptyAllTitle')"
      :hint="repositories.length === 0 ? t('work.emptyNoRepository') : t('work.emptyHint')"
    >
      <RouterLink v-if="repositories.length === 0" class="btn primary" :to="lp('/repositories')" data-test="empty-connect">
        {{ t('repo.add') }}
      </RouterLink>
      <button v-else type="button" class="btn primary" @click="formOpen = true">{{ t('work.add') }}</button>
    </EmptyState>

    <EmptyState
      v-else-if="shown.length === 0"
      icon="work"
      :title="t('work.noMatchTitle')"
      :hint="t('work.noMatchHint')"
    >
      <button type="button" class="btn" data-test="clear-filters-empty" @click="clearFilters">
        {{ t('work.clearFilters') }}
      </button>
    </EmptyState>

    <div v-else class="table-card">
      <table class="data">
        <thead>
          <tr>
            <th scope="col">{{ t('work.colItem') }}</th>
            <th scope="col" class="fit">{{ t('work.colStatus') }}</th>
            <th scope="col" class="fit right">{{ t('work.colRework') }}</th>
            <th scope="col" class="fit right">{{ t('work.colCost') }}</th>
            <th scope="col" class="fit">{{ t('work.colPullRequest') }}</th>
            <th scope="col" class="fit extra">{{ t('work.colCreated') }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in shown" :key="item.id">
            <th scope="row">
              <RouterLink class="primary" :to="lp(`/work/${item.id}`)">{{ item.title }}</RouterLink>
              <span class="sub">
                {{ item.repository_name
                }}<template v-if="item.priority !== 1"
                  >, {{ t('work.priorityNote', { priority: priorityLabel(item.priority) }) }}</template
                ><template v-if="item.parent_id"
                  >, {{ t('work.sliceOf', { parent: parentTitle(item.parent_id) }) }}</template
                ><template v-if="item.children_total > 0"
                  >,
                  {{ t('work.sliceCount', { done: item.children_done, total: item.children_total }) }}</template
                >
              </span>
            </th>
            <td :data-label="t('work.colStatus')">
              <span class="row status">
                <span class="badge" :class="phaseTone(item.phase)">{{ statusText(item) }}</span>
                <span v-if="item.paused" class="badge warn">{{ t('state.paused') }}</span>
                <span v-if="hasOpenProposals(item)" class="badge warn" data-test="proposals-badge">{{
                  tn('count.openProposals', item.open_proposals ?? 0)
                }}</span>
              </span>
              <PipelineLine class="steps" :item="item" compact />
            </td>
            <td :data-label="t('work.colReworkLong')" class="right num">{{ item.rework_rounds }}</td>
            <!-- The tokens stand on the page of the item. Here they are the tooltip of the cost. -->
            <td
              :data-label="t('work.colCost')"
              class="right num nowrap"
              :title="tn('count.tokens', totalTokens(item.usage))"
            >
              {{ formatCost(item.usage) }}
            </td>
            <td :data-label="t('work.colPullRequest')" class="nowrap">
              <a v-if="item.pr_url" :href="item.pr_url" target="_blank" rel="noopener noreferrer"
                >#{{ item.pr_number }}</a
              >
              <span v-else class="muted">{{ t('work.noPullRequest') }}</span>
            </td>
            <td :data-label="t('work.colCreated')" class="nowrap muted extra" :title="formatDateTime(item.created_at)">
              {{ formatRelative(item.created_at) }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <p v-if="state === 'all' && items && items.length >= 200" class="muted small">
      {{ t('work.capNote') }}{{ filtered ? ` ${t('work.capFilterNote')}` : '' }}
    </p>
  </div>

  <ModalDialog :open="formOpen" :label="t('work.add')" @close="formOpen = false">
    <div v-if="repositories.length === 0" class="stack">
      <p>{{ t('work.needRepository') }}</p>
      <div>
        <RouterLink class="btn primary" :to="lp('/repositories')">{{ t('work.connectRepository') }}</RouterLink>
      </div>
    </div>
    <WorkItemForm v-else :repositories="repositories" :initial="prefill" @created="onCreated" @cancel="formOpen = false" />
  </ModalDialog>
</template>

<style scoped>
/* The bar wraps on a narrow screen. The search box takes the room that is left. */
.filters {
  display: flex;
  flex-wrap: wrap;
  align-items: end;
  gap: var(--s3) var(--s4);
  margin: var(--s4) 0;
}

.filters .field {
  flex: 0 1 180px;
}

.filters .field.grow {
  flex: 1 1 240px;
}

/* The search box is as tall as the selects beside it, so the labels line up. */
.filters input[type='search'] {
  box-sizing: border-box;
  height: var(--target);
}

.filters .check-label {
  align-self: end;
}

/* Two badges stand below each other when the table is short of room. */
.status {
  gap: var(--s2);
}

.steps {
  margin-top: var(--s2);
}
</style>
