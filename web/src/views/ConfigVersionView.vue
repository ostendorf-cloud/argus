<script setup lang="ts">
// The versions of the configuration repository: the one that is active, the ones Argus
// found, the diff of each and the history. Activating and rolling back are decisions of the
// signed-in user. Nothing here changes how a session runs yet.
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { ConfigOverview } from '../api/types'
import ConfigChange from '../components/ConfigChange.vue'
import ConfigStateSummary from '../components/ConfigStateSummary.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t } from '../i18n'
import { formatDateTime, formatRelative, shortCommit } from '../lib/format'
import { attempt, reportError } from '../state'

const overview = ref<ConfigOverview | null>(null)
const checking = ref(false)
const failed = ref(false)

function retry(): void {
  failed.value = false
  void load()
}
let timer: ReturnType<typeof setTimeout> | undefined

async function load(): Promise<void> {
  const next = await attempt(() => api.config())
  failed.value = next === undefined && overview.value === null
  if (next) overview.value = next
  // A check that runs on the server is read again until it ends.
  clearTimeout(timer)
  if (next?.syncing) timer = setTimeout(load, 3000)
}
onMounted(load)
onBeforeUnmount(() => clearTimeout(timer))

async function check(): Promise<void> {
  if (checking.value) return
  checking.value = true
  try {
    overview.value = await api.checkConfig()
    clearTimeout(timer)
    if (overview.value.syncing) timer = setTimeout(load, 3000)
  } catch (cause) {
    reportError(cause)
  } finally {
    checking.value = false
  }
}

// After an activation or a rollback the list reshuffles and the button is gone. This line says what
// happened and where the pages that use the version are.
const notice = ref('')
const noticeLine = ref<HTMLParagraphElement | null>(null)

function changed(next: ConfigOverview): void {
  overview.value = next
  notice.value = t('config.changedNotice', { commit: shortCommit(next.active?.commit_sha ?? '') })
  void nextTick(() => noticeLine.value?.focus())
}

const hasRepository = computed(() => overview.value !== null && overview.value.repository !== '')

const errorText = computed(() => {
  const o = overview.value
  if (!o || o.check_error_kind === '') return ''
  if (o.check_error_kind === 'unreachable') return t('config.checkError.unreachable')
  if (o.check_error_kind === 'token') return t('config.checkError.token')
  return t('config.checkError.failed', { reason: o.check_error })
})
</script>

<template>
  <PageHeader :title="t('config.title')" :description="t('config.description')" keep-title>
    <template v-if="hasRepository" #actions>
      <button
        type="button"
        class="btn"
        :disabled="checking || overview?.syncing"
        data-test="config-check"
        @click="check"
      >
        {{ checking || overview?.syncing ? t('config.checking') : t('config.checkNow') }}
      </button>
    </template>
  </PageHeader>

  <div class="page">
    <LoadFailed v-if="overview === null && failed" @retry="retry" />
    <SkeletonList v-else-if="overview === null" :rows="4" tall :label="t('state.loading')" />

    <EmptyState
      v-else-if="!hasRepository"
      icon="repositories"
      :title="t('config.noRepositoryTitle')"
      :hint="t('config.noRepositoryHint')"
      data-test="config-no-repository"
    >
      <RouterLink class="btn primary" :to="lp('/profile')">{{ t('config.toProfile') }}</RouterLink>
    </EmptyState>

    <template v-else>
      <p v-if="notice !== ''" ref="noticeLine" class="card" role="status" tabindex="-1" data-test="config-changed">
        {{ notice }}
        <RouterLink :to="lp('/pipelines')">{{ t('nav.pipelines') }}</RouterLink>
        <RouterLink :to="lp('/knowledge')">{{ t('nav.knowledge') }}</RouterLink>
      </p>
      <p class="muted" data-test="config-not-used">{{ t('config.notUsedYet') }}</p>

      <section class="card stack" aria-labelledby="config-repo">
        <h2 id="config-repo">{{ t('config.repository') }}</h2>
        <p class="mono" data-test="config-repository">{{ overview.repository }}</p>
        <p class="muted small" data-test="config-checked">
          {{
            overview.checked_at
              ? t('config.checkedAt', { when: `${formatRelative(overview.checked_at)}, ${formatDateTime(overview.checked_at)}` })
              : t('config.neverChecked')
          }}
        </p>
        <p v-if="errorText !== ''" class="form-error" role="alert" data-test="config-check-error">{{ errorText }}</p>
        <p v-if="overview.tags_truncated" class="muted small" data-test="config-tags-truncated">
          {{ t('config.tagsTruncated') }}
        </p>
      </section>

      <section class="card stack" aria-labelledby="config-active" data-test="config-active">
        <h2 id="config-active">{{ t('config.active') }}</h2>
        <ConfigStateSummary v-if="overview.active" :state="overview.active" />
        <p v-else class="muted" data-test="config-none-active">{{ t('config.noneActive') }}</p>
      </section>

      <section v-if="overview.previous" class="card stack" aria-labelledby="config-previous" data-test="config-previous">
        <h2 id="config-previous">{{ t('config.previous') }}</h2>
        <ConfigStateSummary :state="overview.previous" />
        <ConfigChange :key="overview.previous.id" :state="overview.previous" mode="rollback" @changed="changed" />
      </section>

      <section class="stack" aria-labelledby="config-candidates">
        <h2 id="config-candidates">{{ t('config.candidates') }}</h2>
        <p v-if="overview.candidates.length === 0" class="muted" data-test="config-no-candidates">
          {{ t('config.noCandidates') }}
        </p>
        <article v-for="state in overview.candidates" :key="state.id" class="card stack" data-test="config-candidate">
          <ConfigStateSummary :state="state" />
          <ConfigChange :state="state" mode="activate" @changed="changed" />
        </article>
      </section>

      <section class="card stack" aria-labelledby="config-history" data-test="config-history">
        <h2 id="config-history">{{ t('config.history') }}</h2>
        <p v-if="overview.history.length === 0" class="muted">{{ t('config.noHistory') }}</p>
        <ul v-else class="history">
          <li v-for="entry in overview.history" :key="entry.id" data-test="config-history-entry">
            <time class="muted small num" :datetime="entry.at">{{ formatDateTime(entry.at) }}</time>
            <span>
              {{
                entry.kind === 'rollback'
                  ? t('config.historyRollback', { commit: shortCommit(entry.commit_sha) })
                  : t('config.historyActivate', { commit: shortCommit(entry.commit_sha) })
              }}
            </span>
            <span v-if="entry.ref_name" class="muted small">{{ entry.ref_name }}</span>
            <span v-if="entry.loosening_count > 0" class="badge warn">
              {{ t('config.historyLoosening', { count: entry.loosening_count }) }}
            </span>
          </li>
        </ul>
      </section>
    </template>
  </div>
</template>

<style scoped>
.history {
  display: grid;
  gap: var(--s2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.history li {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s3);
}
</style>
