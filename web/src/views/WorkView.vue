<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, type ListState } from '../api/client'
import type { Repository, WorkItem } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineLine from '../components/PipelineLine.vue'
import SkeletonList from '../components/SkeletonList.vue'
import WorkItemForm from '../components/WorkItemForm.vue'
import { lp, t, tn } from '../i18n'
import { formatCost, formatDateTime, formatRelative, totalTokens } from '../lib/format'
import { usePolling } from '../lib/poll'
import { phaseTone, priorityLabel, statusText } from '../lib/status'
import { reportError } from '../state'

const state = ref<ListState>('open')
const items = ref<WorkItem[] | null>(null)
const repositories = ref<Repository[]>([])
const formOpen = ref(false)

async function load(): Promise<void> {
  const wanted = state.value
  try {
    const [list, repos] = await Promise.all([api.workItems(wanted), api.repositories()])
    if (wanted !== state.value) return
    items.value = list
    repositories.value = repos
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)
watch(state, () => void load())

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
        <button type="button" :aria-pressed="state === 'open'" @click="state = 'open'">
          {{ t('work.filterOpen') }}
        </button>
        <button type="button" :aria-pressed="state === 'all'" @click="state = 'all'">
          {{ t('work.filterAll') }}
        </button>
      </div>
      <p v-if="items" class="muted small num">{{ tn('count.workItems', items.length) }}</p>
    </div>

    <SkeletonList v-if="items === null" :rows="6" :label="t('work.loading')" />

    <EmptyState
      v-else-if="items.length === 0"
      icon="work"
      :title="state === 'open' ? t('work.emptyOpenTitle') : t('work.emptyAllTitle')"
      :hint="t('work.emptyHint')"
    >
      <button type="button" class="btn primary" @click="formOpen = true">{{ t('work.add') }}</button>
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
          <tr v-for="item in items" :key="item.id">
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
      {{ t('work.capNote') }}
    </p>
  </div>

  <ModalDialog :open="formOpen" :label="t('work.add')" @close="formOpen = false">
    <div v-if="repositories.length === 0" class="stack">
      <p>{{ t('work.needRepository') }}</p>
      <div>
        <RouterLink class="btn primary" :to="lp('/repositories')">{{ t('work.connectRepository') }}</RouterLink>
      </div>
    </div>
    <WorkItemForm v-else :repositories="repositories" @created="onCreated" @cancel="formOpen = false" />
  </ModalDialog>
</template>

<style scoped>
/* Two badges stand below each other when the table is short of room. */
.status {
  gap: var(--s2);
}

.steps {
  margin-top: var(--s2);
}
</style>
