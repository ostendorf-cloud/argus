<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '../api/client'
import type { PipelineList } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineChangeForm from '../components/PipelineChangeForm.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn, type MessageKey } from '../i18n'
import { shortCommit } from '../lib/format'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const list = ref<PipelineList | null>(null)

async function load(): Promise<void> {
  try {
    list.value = await api.pipelines()
  } catch (cause) {
    reportError(cause)
  }
}

usePolling(load)

const hasRepository = computed(() => (list.value?.config_repository ?? '') !== '')

function kindLabel(kind: string): string {
  return kind === 'refinement' || kind === 'development' ? t(`pipelines.kind.${kind}` as MessageKey) : kind
}

const example = 'pipeline/docs.yaml'
</script>

<template>
  <PageHeader :title="t('nav.pipelines')" :description="t('pipelines.description')" width="narrow">
    <template v-if="hasRepository" #actions>
      <RouterLink class="btn primary" :to="lp('/pipelines/new')" data-test="pipeline-new">
        <AppIcon name="plus" :size="16" />
        {{ t('pipelines.new') }}
      </RouterLink>
    </template>
  </PageHeader>

  <div class="page narrow stack">
    <SkeletonList v-if="list === null" :rows="2" :label="t('pipelines.loading')" />

    <template v-else>
      <EmptyState v-if="list.built_in" icon="pipeline" :title="t('pipelines.empty.title')" data-test="pipelines-empty">
        <template #default>
          <p class="muted hint" data-test="pipelines-empty-hint">
            {{
              hasRepository
                ? t('pipelines.empty.hint', { path: 'pipeline/', example })
                : t('pipelines.empty.noRepository', { path: 'pipeline/', example })
            }}
          </p>
          <RouterLink v-if="!hasRepository" class="btn" :to="lp('/profile')">{{ t('pipelines.empty.profile') }}</RouterLink>
          <RouterLink v-else class="btn" :to="lp('/knowledge/config')">{{ t('pipelines.empty.versions') }}</RouterLink>
        </template>
      </EmptyState>

      <p v-else-if="list.commit" class="muted small" data-test="pipelines-version">
        {{ t('pipelines.activeVersion', { commit: shortCommit(list.commit), repository: list.config_repository }) }}
      </p>

      <EmptyState
        v-if="list.pipelines.length === 0"
        icon="pipeline"
        :title="t('pipelines.noneAtAll.title')"
        :hint="t('pipelines.noneAtAll.hint')"
      />

      <ul v-else class="rows" :aria-label="t('pipelines.listLabel')" data-test="pipeline-list">
        <li v-for="pipeline in list.pipelines" :key="pipeline.name" data-test="pipeline-row">
          <div class="line">
            <RouterLink class="name" :to="lp(`/pipelines/${encodeURIComponent(pipeline.name)}`)" data-test="pipeline-link">{{
              pipeline.name
            }}</RouterLink>
            <span class="badge" data-test="pipeline-kind">{{ kindLabel(pipeline.kind) }}</span>
            <span v-if="pipeline.built_in" class="badge active" data-test="pipeline-built-in">{{ t('pipelines.builtIn') }}</span>
          </div>
          <p data-test="pipeline-description">{{ pipeline.description }}</p>
          <p class="muted small">{{ tn('count.pipelineSteps', pipeline.steps.length) }}</p>
        </li>
      </ul>

      <p v-if="hasRepository" class="muted small" data-test="pipelines-takes-effect">{{ t('pipelines.takesEffect') }}</p>

      <PipelineChangeForm :has-repository="hasRepository" />
    </template>
  </div>
</template>

<style scoped>
.notice {
  border-left: 3px solid var(--accent);
}

.line {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}

.name {
  font-weight: 650;
  overflow-wrap: anywhere;
}

.hint {
  max-width: 60ch;
}
</style>
