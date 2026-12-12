<script setup lang="ts">
// Search over the skills and the decision records of the active configuration state and of
// every repository. The text of a skill or a record comes from a repository that other people
// can write to: this view shows it as plain text, never as markup, and the server has capped it.
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { KnowledgeItem, KnowledgeList, Repository } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn } from '../i18n'
import { adrStatusText } from '../lib/adr'
import { shortCommit } from '../lib/format'
import {
  hasActiveKnowledgeFilter,
  knowledgeKinds,
  knowledgeParams,
  knowledgeScopes,
  parseKnowledgeFilters,
  toKnowledgeQuery,
  type KnowledgeFilters,
} from '../lib/knowledgeFilter'
import { reportError } from '../state'

const route = useRoute()
const router = useRouter()

// The filters live in the URL query, so a link and a reload keep them.
const filters = computed(() => parseKnowledgeFilters(route.query))
const filtered = computed(() => hasActiveKnowledgeFilter(filters.value))

function update(patch: Partial<KnowledgeFilters>): void {
  void router.replace({ query: toKnowledgeQuery({ ...filters.value, ...patch }) })
}

function clearFilters(): void {
  void router.replace({ query: {} })
}

// The text box keeps its own value, so typing does not wait for the route.
const search = ref(filters.value.q)
watch(
  () => filters.value.q,
  (value) => {
    if (value.trim() !== search.value.trim()) search.value = value
  },
)

const list = ref<KnowledgeList | null>(null)
const failed = ref(false)
const repositories = ref<Repository[]>([])

// An answer that arrives after a newer request was sent is dropped.
let latest = 0
let timer: ReturnType<typeof setTimeout> | undefined

async function load(): Promise<void> {
  const mine = ++latest
  try {
    const [found, repos] = await Promise.all([api.knowledge(knowledgeParams(filters.value)), api.repositories()])
    if (mine !== latest) return
    list.value = found
    repositories.value = repos
    failed.value = false
  } catch (cause) {
    if (mine === latest) {
      failed.value = true
      reportError(cause)
    }
  }
}

function retry(): void {
  failed.value = false
  void load()
}

onMounted(load)
// Typing sends one request after a short pause, a select sends at once.
watch(filters, () => {
  clearTimeout(timer)
  timer = setTimeout(load, 200)
})
onBeforeUnmount(() => {
  clearTimeout(timer)
  latest++
})

// A tag or a repository from the link that the server does not list stays selectable, so the
// select never shows a blank for a set filter.
const tagOptions = computed(() => {
  const tags = new Set(list.value?.tags ?? [])
  if (filters.value.tag) tags.add(filters.value.tag)
  return [...tags].sort()
})

const repositoryOptions = computed(() => {
  const byId = new Map(repositories.value.map((repository) => [repository.id, repository.name]))
  if (filters.value.repo && !byId.has(filters.value.repo)) byId.set(filters.value.repo, filters.value.repo)
  return [...byId].map(([id, name]) => ({ id, name })).sort((a, b) => a.name.localeCompare(b.name))
})

/** Only a link to GitHub is a link. A value from anywhere else shows as text. */
function safeUrl(url: string): string {
  return url.startsWith('https://github.com/') ? url : ''
}

function where(item: KnowledgeItem): string {
  if (item.scope === 'global') return t('knowledge.scope.global')
  // A skill of the owner for one repository shows the repository it belongs to.
  if (item.scope === 'owner') return t('knowledge.scope.ownerFor', { repository: item.repository_name })
  return item.repository_name
}

function rowKey(item: KnowledgeItem): string {
  return `${item.kind}/${item.scope}/${item.repository_id}/${item.name}`
}
</script>

<template>
  <PageHeader :title="t('nav.knowledge')" :description="t('knowledge.description')" width="wide">
    <template #actions>
      <RouterLink class="btn" :to="lp('/knowledge/config')" data-test="knowledge-config-link">
        <AppIcon name="settings" :size="18" />
        {{ t('knowledge.configLink') }}
      </RouterLink>
    </template>
  </PageHeader>

  <div class="page wide">
    <div class="filters" role="search" :aria-label="t('knowledge.filtersLabel')">
      <div class="field grow">
        <label for="kf-q">{{ t('knowledge.searchLabel') }}</label>
        <input
          id="kf-q"
          v-model="search"
          type="search"
          autocomplete="off"
          :placeholder="t('knowledge.searchPlaceholder')"
          data-test="knowledge-search"
          @input="update({ q: search })"
        />
      </div>
      <div class="field">
        <label for="kf-kind">{{ t('knowledge.kindLabel') }}</label>
        <select
          id="kf-kind"
          :value="filters.kind"
          data-test="knowledge-kind"
          @change="update({ kind: ($event.target as HTMLSelectElement).value as KnowledgeFilters['kind'] })"
        >
          <option value="">{{ t('knowledge.anyKind') }}</option>
          <option v-for="kind in knowledgeKinds" :key="kind" :value="kind">{{ t(`knowledge.kind.${kind}`) }}</option>
        </select>
      </div>
      <div class="field">
        <label for="kf-scope">{{ t('knowledge.scopeLabel') }}</label>
        <select
          id="kf-scope"
          :value="filters.scope"
          data-test="knowledge-scope"
          @change="update({ scope: ($event.target as HTMLSelectElement).value as KnowledgeFilters['scope'] })"
        >
          <option value="">{{ t('knowledge.anyScope') }}</option>
          <option v-for="scope in knowledgeScopes" :key="scope" :value="scope" :title="t(`knowledge.scopeHelp.${scope}`)">
            {{ t(`knowledge.scope.${scope}`) }}
          </option>
        </select>
      </div>
      <div class="field">
        <label for="kf-repo">{{ t('knowledge.repositoryLabel') }}</label>
        <select
          id="kf-repo"
          :value="filters.repo"
          :disabled="filters.scope === 'global' || filters.scope === 'owner'"
          data-test="knowledge-repository"
          @change="update({ repo: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">{{ t('knowledge.anyRepository') }}</option>
          <option v-for="repository in repositoryOptions" :key="repository.id" :value="repository.id">
            {{ repository.name }}
          </option>
        </select>
      </div>
      <div class="field">
        <label for="kf-tag">{{ t('knowledge.tagLabel') }}</label>
        <select
          id="kf-tag"
          :value="filters.tag"
          :disabled="filters.kind === 'decision'"
          data-test="knowledge-tag"
          @change="update({ tag: ($event.target as HTMLSelectElement).value })"
        >
          <option value="">{{ t('knowledge.anyTag') }}</option>
          <option v-for="tag in tagOptions" :key="tag" :value="tag">{{ tag }}</option>
        </select>
      </div>
      <button type="button" class="btn" data-test="clear-filters" :disabled="!filtered" @click="clearFilters">
        {{ t('knowledge.clearFilters') }}
      </button>
    </div>

    <LoadFailed v-if="list === null && failed" @retry="retry" />
    <SkeletonList v-else-if="list === null" :rows="5" :label="t('knowledge.loading')" />

    <EmptyState
      v-else-if="list.items.length === 0"
      icon="book"
      :title="filtered ? t('knowledge.noMatchTitle') : t('knowledge.emptyTitle')"
      :hint="filtered ? t('knowledge.noMatchHint') : t('knowledge.emptyHint')"
      data-test="knowledge-empty"
    >
      <button v-if="filtered" type="button" class="btn" @click="clearFilters">{{ t('knowledge.clearFilters') }}</button>
      <RouterLink v-else class="btn" :to="lp('/repositories')">{{ t('knowledge.toRepositories') }}</RouterLink>
    </EmptyState>

    <template v-else>
      <p class="muted small num" data-test="knowledge-count" aria-live="polite">
        {{ tn('count.knowledge', list.items.length) }}
      </p>
      <p class="muted small" data-test="knowledge-terms">{{ t('knowledge.termsHelp') }}</p>
      <div class="table-card">
        <table class="data">
          <thead>
            <tr>
              <th scope="col">{{ t('knowledge.colSkill') }}</th>
              <th scope="col" class="fit">{{ t('knowledge.colScope') }}</th>
              <th scope="col">{{ t('knowledge.colApplies') }}</th>
              <th scope="col" class="fit" :title="t('knowledge.ciJobHelp')">{{ t('knowledge.colCiJob') }}</th>
              <th scope="col" class="fit">{{ t('knowledge.colVersion') }}</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="item in list.items" :key="rowKey(item)" data-test="knowledge-row">
              <th v-if="item.kind === 'decision'" scope="row" data-test="knowledge-record">
                <RouterLink class="primary" :to="lp(`/knowledge/decisions/${item.id ?? ''}`)" data-test="knowledge-record-link">{{
                  item.name
                }}</RouterLink>
                <span v-if="item.status" class="badge" :class="item.status === 'accepted' ? 'good' : ''">{{ adrStatusText(item.status) }}</span>
                <span v-if="item.problem !== ''" class="badge bad" data-test="knowledge-problem" :title="item.problem">
                  {{ t('knowledge.problem') }}
                </span>
                <span v-if="item.duplicate" class="badge bad" data-test="knowledge-duplicate">{{ t('records.duplicateBadge') }}</span>
                <span v-if="item.from_config" class="badge" data-test="knowledge-from-config">{{ t('records.fromConfigBadge') }}</span>
                <span v-if="item.problem !== ''" class="sub" data-test="knowledge-problem-text">{{ item.problem }}</span>
                <span v-else class="sub">{{ item.title }}</span>
              </th>
              <th v-else scope="row">
                <a
                  v-if="safeUrl(item.source_url) !== ''"
                  class="primary"
                  :href="safeUrl(item.source_url)"
                  target="_blank"
                  rel="noopener noreferrer"
                  :aria-label="t('knowledge.sourceLabel', { name: item.name })"
                  data-test="knowledge-source"
                  >{{ item.name }}</a
                >
                <span v-else class="primary">{{ item.name }}</span>
                <span v-if="item.problem !== ''" class="badge bad" data-test="knowledge-problem" :title="item.problem">
                  {{ t('knowledge.problem') }}
                </span>
                <span v-if="item.problem !== ''" class="sub" data-test="knowledge-problem-text">{{ item.problem }}</span>
                <span v-else-if="item.description !== ''" class="sub">{{ item.description }}</span>
              </th>
              <td :data-label="t('knowledge.colScope')">
                <span class="badge" :class="item.scope === 'global' ? 'good' : ''" data-test="knowledge-scope-badge">{{
                  where(item)
                }}</span>
              </td>
              <td v-if="item.kind === 'decision'" :data-label="t('knowledge.colApplies')">
                <span class="sub">{{ item.description }}</span>
              </td>
              <td v-else :data-label="t('knowledge.colApplies')">
                <span v-if="item.tags.length > 0" class="row tags" data-test="knowledge-tags">
                  <span v-for="tag in item.tags" :key="tag" class="badge">{{ tag }}</span>
                </span>
                <span v-for="glob in item.paths" :key="glob" class="sub mono" data-test="knowledge-path">{{ glob }}</span>
                <span v-if="item.tags.length === 0 && item.paths.length === 0" class="muted">{{ t('knowledge.always') }}</span>
              </td>
              <td :data-label="t('knowledge.colCiJob')" class="nowrap">
                <span v-if="item.kind === 'decision'" class="muted">{{ t('knowledge.noCiJob') }}</span>
                <span v-else-if="item.ci_job !== ''" class="mono">{{ item.ci_job }}</span>
                <span v-else class="muted">{{ t('knowledge.noCiJob') }}</span>
              </td>
              <td :data-label="t('knowledge.colVersion')" class="nowrap">
                <span v-if="item.version !== ''" class="mono" :title="item.version" data-test="knowledge-version">{{
                  shortCommit(item.version)
                }}</span>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
  </div>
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

.tags {
  gap: var(--s2);
  flex-wrap: wrap;
}
</style>
