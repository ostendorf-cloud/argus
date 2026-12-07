<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, type ListState } from '../api/client'
import type { Repository, WorkItem } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import WorkItemForm from '../components/WorkItemForm.vue'
import { formatCost, formatDateTime, formatInt, formatRelative, formatTokens, totalTokens } from '../lib/format'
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

function onCreated(): void {
  formOpen.value = false
  void refresh()
}
</script>

<template>
  <PageHeader title="Work" description="Every work item and where it stands in the pipeline.">
    <template #actions>
      <button type="button" class="btn primary" data-test="add-work-item" @click="formOpen = true">
        <AppIcon name="plus" :size="18" />
        Add work item
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <div class="toolbar">
      <div class="segmented" role="group" aria-label="Filter work items">
        <button type="button" :aria-pressed="state === 'open'" @click="state = 'open'">Open</button>
        <button type="button" :aria-pressed="state === 'all'" @click="state = 'all'">All</button>
      </div>
      <p v-if="items" class="muted small num">
        {{ items.length }} {{ items.length === 1 ? 'work item' : 'work items' }}
      </p>
    </div>

    <SkeletonList v-if="items === null" :rows="6" label="Loading work items" />

    <EmptyState
      v-else-if="items.length === 0"
      icon="work"
      :title="state === 'open' ? 'No open work items' : 'No work items yet'"
      hint="Add a work item with a plan, and Argus implements, reviews and merges it."
    >
      <button type="button" class="btn primary" @click="formOpen = true">Add work item</button>
    </EmptyState>

    <div v-else class="table-card">
      <table class="data">
        <thead>
          <tr>
            <th scope="col">Work item</th>
            <th scope="col" class="fit">Status</th>
            <th scope="col" class="fit right">Rework</th>
            <th scope="col" class="fit right">Cost</th>
            <th scope="col" class="fit right">Tokens</th>
            <th scope="col" class="fit">Pull request</th>
            <th scope="col" class="fit">Created</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in items" :key="item.id">
            <th scope="row">
              <RouterLink class="primary" :to="`/work/${item.id}`">{{ item.title }}</RouterLink>
              <span class="sub">
                {{ item.repository_name
                }}<template v-if="item.priority !== 1">, {{ priorityLabel(item.priority).toLowerCase() }} priority</template>
              </span>
            </th>
            <td data-label="Status">
              <span class="row status">
                <span class="badge" :class="phaseTone(item.phase)">{{ statusText(item) }}</span>
                <span v-if="item.paused" class="badge warn">Paused</span>
              </span>
            </td>
            <td data-label="Rework rounds" class="right num">{{ item.rework_rounds }}</td>
            <td data-label="Cost" class="right num nowrap">{{ formatCost(item.usage.estimated_cost_usd) }}</td>
            <td data-label="Tokens" class="right num" :title="`${formatInt(totalTokens(item.usage))} tokens`">
              {{ formatTokens(totalTokens(item.usage)) }}
            </td>
            <td data-label="Pull request" class="nowrap">
              <a v-if="item.pr_url" :href="item.pr_url" target="_blank" rel="noopener noreferrer">#{{ item.pr_number }}</a>
              <span v-else class="muted">None yet</span>
            </td>
            <td data-label="Created" class="nowrap muted" :title="formatDateTime(item.created_at)">
              {{ formatRelative(item.created_at) }}
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <p v-if="state === 'all' && items && items.length >= 200" class="muted small">
      The list shows the newest 200 work items.
    </p>
  </div>

  <ModalDialog :open="formOpen" label="Add work item" @close="formOpen = false">
    <div v-if="repositories.length === 0" class="stack">
      <p>A work item belongs to a repository, and none is connected yet.</p>
      <div><RouterLink class="btn primary" to="/repositories">Connect a repository</RouterLink></div>
    </div>
    <WorkItemForm v-else :repositories="repositories" @created="onCreated" />
  </ModalDialog>
</template>

<style scoped>
.status {
  gap: 6px;
  flex-wrap: nowrap;
}

/* In the stacked layout of a narrow screen two badges may wrap. */
@container (max-width: 760px) {
  .status {
    flex-wrap: wrap;
  }
}
</style>
