<script setup lang="ts">
import { ref } from 'vue'
import { api, ApiError } from '../api/client'
import type { Pipeline } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineFlow from '../components/PipelineFlow.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, type MessageKey } from '../i18n'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const props = defineProps<{ name: string }>()

const pipeline = ref<Pipeline | null>(null)
const missing = ref(false)
/** The open work item that changes the file, and the version of the file a delete refers to. */
const openChange = ref('')
const base = ref('')
const confirming = ref(false)
const busy = ref(false)
const removed = ref('')

async function load(): Promise<void> {
  try {
    pipeline.value = await api.pipeline(props.name)
    missing.value = false
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 404) {
      missing.value = true
      return
    }
    reportError(cause)
    return
  }
  // The source adds the open work item and the base of a delete. The page works without it.
  try {
    const source = await api.pipelineSource(props.name)
    openChange.value = source.open_work_item_id ?? ''
    base.value = source.base ?? ''
  } catch {
    openChange.value = ''
  }
}

async function remove(): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    removed.value = (await api.removePipeline(props.name, base.value)).work_item_id
    confirming.value = false
  } catch (cause) {
    confirming.value = false
    reportError(cause)
    await load()
  } finally {
    busy.value = false
  }
}

usePolling(load)

function kindLabel(kind: string): string {
  return kind === 'refinement' || kind === 'development' ? t(`pipelines.kind.${kind}` as MessageKey) : kind
}
</script>

<template>
  <PageHeader :title="pipeline?.name ?? t('nav.pipeline')" :description="pipeline?.description" keep-title width="narrow">
    <template #above>
      <RouterLink class="back" :to="lp('/pipelines')" data-test="pipeline-back">
        <AppIcon name="back" :size="16" />
        {{ t('pipelines.back') }}
      </RouterLink>
    </template>
    <template v-if="pipeline !== null" #actions>
      <RouterLink class="btn primary" :to="lp(`/pipelines/${encodeURIComponent(pipeline.name)}/edit`)" data-test="pipeline-edit">
        <AppIcon name="edit" :size="16" />
        {{ pipeline.built_in ? t('pipelines.editBuiltIn') : t('pipelines.edit') }}
      </RouterLink>
      <button v-if="!pipeline.built_in" type="button" class="btn danger" data-test="pipeline-delete" @click="confirming = true">
        {{ t('pipelines.delete') }}
      </button>
    </template>
  </PageHeader>

  <div class="page narrow stack">
    <EmptyState v-if="missing" icon="pipeline" :title="t('pipelines.notFound')">
      <RouterLink class="btn" :to="lp('/pipelines')">{{ t('pipelines.back') }}</RouterLink>
    </EmptyState>
    <SkeletonList v-else-if="pipeline === null" :rows="3" :label="t('pipelines.loading')" />

    <template v-else>
      <div class="meta" data-test="pipeline-meta">
        <span class="badge" data-test="pipeline-kind">{{ kindLabel(pipeline.kind) }}</span>
        <span v-if="pipeline.built_in" class="badge active" data-test="pipeline-built-in">{{ t('pipelines.builtIn') }}</span>
        <span v-if="pipeline.path">{{ t('pipelines.file') }}: <code>{{ pipeline.path }}</code></span>
      </div>
      <p class="muted small" data-test="pipeline-takes-effect">{{ t('pipelines.takesEffect') }}</p>
      <p v-if="openChange !== '' && removed === ''" class="notice" data-test="pipeline-open-change">
        {{ t('pipelines.openChange') }}
        <RouterLink :to="lp(`/work/${openChange}`)" data-test="pipeline-open-change-link">{{ t('pipelines.change.open') }}</RouterLink>
      </p>
      <p v-if="removed !== ''" class="notice" role="status" data-test="pipeline-removed">
        {{ t('pipelines.deleted') }}
        <RouterLink :to="lp(`/work/${removed}`)" data-test="pipeline-removed-link">{{ t('pipelines.change.open') }}</RouterLink>
      </p>
      <h2 class="section-title">{{ t('pipelines.stepsTitle') }}</h2>
      <PipelineFlow :steps="pipeline.steps" />
    </template>
  </div>

  <ModalDialog :open="confirming" :label="t('pipelines.deleteTitle', { name: props.name })" @close="confirming = false">
    <div class="stack" data-test="pipeline-delete-dialog">
      <p>{{ t('pipelines.deleteText', { path: pipeline?.path ?? '' }) }}</p>
      <div class="btn-group">
        <button type="button" class="btn danger" :disabled="busy" data-test="pipeline-delete-confirm" @click="remove">
          {{ t('pipelines.deleteConfirm') }}
        </button>
        <button type="button" class="btn" @click="confirming = false">{{ t('action.cancel') }}</button>
      </div>
    </div>
  </ModalDialog>
</template>

<style scoped>
.notice {
  border-left: 3px solid var(--accent);
}

.back {
  display: inline-flex;
  align-items: center;
  gap: var(--s1);
  font-size: 0.9rem;
}
</style>
