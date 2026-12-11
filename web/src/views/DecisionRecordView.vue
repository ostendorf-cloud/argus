<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { ADRProposal, DecisionRecord, DecisionRecordCreated, Repository } from '../api/types'
import AdrForm from '../components/AdrForm.vue'
import LoadFailed from '../components/LoadFailed.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t } from '../i18n'
import { adrNumber, adrStatusText, adrTone, emptyProposal } from '../lib/adr'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

// One decision record. The file in the repository is the truth: this page shows what the
// last read found and cannot change it. A new record that replaces this one is a work item
// that adds a file. The text comes from a repository that other people write to, so it
// shows as Markdown without raw markup and the problem shows as plain text.
const props = defineProps<{ id: string }>()

const record = ref<DecisionRecord | null>(null)
const repositories = ref<Repository[]>([])
const replacing = ref(false)
const failed = ref(false)
const created = ref<DecisionRecordCreated | null>(null)

async function load(): Promise<void> {
  try {
    const [found, repos] = await Promise.all([api.decisionRecord(props.id), api.repositories()])
    record.value = found
    repositories.value = repos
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
watch(
  () => props.id,
  () => {
    record.value = null
    replacing.value = false
    created.value = null
    void load()
  },
)

const heading = computed(() => (record.value ? `${adrNumber(record.value.number)} ${record.value.title}` : t('nav.decisionRecord')))
const scope = computed(() => (record.value?.scope === 'global' ? t('adr.scope.global') : (record.value?.repository_name ?? '')))
// Only a record that reads fine can be replaced. The text of the new one is written fresh.
const canReplace = computed(() => {
  const r = record.value
  return r !== null && r.status === 'accepted' && r.problem === '' && !r.duplicate
})
const body = computed(() => {
  // The title stands in the header already.
  const text = record.value?.body ?? ''
  return text.replace(/^#\s.*\n+/, '')
})
const initial = computed<ADRProposal>(() => ({ ...emptyProposal(), title: '' }))

/** Only a link to GitHub is a link. A value from anywhere else shows as text. */
function safeUrl(url: string): string {
  return url.startsWith('https://github.com/') ? url : ''
}

function onSaved(result: DecisionRecordCreated): void {
  replacing.value = false
  created.value = result
}
</script>

<template>
  <PageHeader :title="heading" keep-title width="narrow">
    <template #above>
      <RouterLink class="muted small" :to="lp('/knowledge?kind=decision')">{{ t('records.back') }}</RouterLink>
    </template>
  </PageHeader>

  <div class="page narrow">
    <LoadFailed v-if="record === null && failed" @retry="retry" />
    <SkeletonList v-else-if="record === null" :rows="4" :label="t('decisions.loading')" />

    <article v-else class="card stack" data-test="record-detail">
      <div class="row meta">
        <span v-if="record.status !== ''" class="badge" :class="adrTone(record.status)" data-test="record-status">{{
          adrStatusText(record.status)
        }}</span>
        <span>{{ scope }}</span>
        <span v-if="record.from_config" class="badge" data-test="record-from-config">{{ t('records.fromConfigBadge') }}</span>
        <span v-if="record.date !== ''" class="muted">{{ record.date }}</span>
      </div>

      <p v-if="record.problem !== ''" class="form-error" role="alert" data-test="record-problem">
        {{ t('records.invalid') }} {{ record.problem }}
      </p>
      <p v-if="record.duplicate" class="form-error" role="alert" data-test="record-duplicate">{{ t('records.duplicate') }}</p>

      <p v-if="record.superseded_by > 0" class="small" data-test="record-superseded-by">
        {{ t('records.supersededBy') }}:
        <RouterLink v-if="record.superseded_by_id" :to="lp(`/knowledge/decisions/${record.superseded_by_id}`)">{{
          adrNumber(record.superseded_by)
        }}</RouterLink>
        <span v-else>{{ adrNumber(record.superseded_by) }}</span>
      </p>
      <p class="small">
        {{ t('records.source') }}:
        <a
          v-if="safeUrl(record.source_url) !== ''"
          :href="safeUrl(record.source_url)"
          target="_blank"
          rel="noopener noreferrer"
          data-test="record-source"
          >{{ record.path }}</a
        >
        <span v-else class="mono">{{ record.path }}</span>
      </p>

      <p v-if="created" class="small" data-test="record-created">
        {{ t('records.asWorkItem') }}
        <RouterLink :to="lp(`/work/${created.work_item_id}`)" data-test="record-created-link">{{ t('nav.workItem') }}</RouterLink>
      </p>

      <AdrForm
        v-if="replacing"
        mode="supersede"
        :repositories="repositories"
        :initial="initial"
        :repository-id="record.repository_id"
        :supersedes-number="record.number"
        lock-scope
        id-prefix="record-supersede"
        @saved="onSaved"
        @cancel="replacing = false"
      />
      <template v-else>
        <section v-if="body.trim() !== ''" class="stack tight" data-test="record-body">
          <MarkdownText :source="body" />
        </section>
        <div v-if="canReplace && !created" class="row actions">
          <button type="button" class="btn" data-test="record-supersede" @click="replacing = true">
            {{ t('records.supersede') }}
          </button>
        </div>
        <p class="muted small">{{ t('records.fileHint') }}</p>
      </template>
    </article>
  </div>
</template>

<style scoped>
.meta {
  gap: var(--s3);
}

.tight {
  gap: var(--s2);
}

.actions {
  flex-wrap: wrap;
}
</style>
