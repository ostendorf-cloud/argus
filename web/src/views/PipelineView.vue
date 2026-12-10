<script setup lang="ts">
import { ref } from 'vue'
import { api, ApiError } from '../api/client'
import type { Pipeline } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineFlow from '../components/PipelineFlow.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, type MessageKey } from '../i18n'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const props = defineProps<{ name: string }>()

const pipeline = ref<Pipeline | null>(null)
const missing = ref(false)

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
  </PageHeader>

  <div class="page narrow stack">
    <p class="card notice" role="note">{{ t('pipelines.engineNotice') }}</p>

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
      <h2 class="section-title">{{ t('pipelines.stepsTitle') }}</h2>
      <PipelineFlow :steps="pipeline.steps" />
    </template>
  </div>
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
