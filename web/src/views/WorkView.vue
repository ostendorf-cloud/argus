<script setup lang="ts">
import { ref, watch } from 'vue'
import { api, type ListState } from '../api/client'
import type { Repository, WorkItem } from '../api/types'
import WorkItemForm from '../components/WorkItemForm.vue'
import { formatCost, formatRelative, formatTokens, totalTokens } from '../lib/format'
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
  <div class="page">
    <div class="page-head">
      <h1>Work</h1>
      <div class="row">
        <div class="segmented" role="group" aria-label="Filter work items">
          <button type="button" :aria-pressed="state === 'open'" @click="state = 'open'">Open</button>
          <button type="button" :aria-pressed="state === 'all'" @click="state = 'all'">All</button>
        </div>
      </div>
    </div>

    <details class="card" :open="formOpen" @toggle="formOpen = ($event.target as HTMLDetailsElement).open">
      <summary>Add work item</summary>
      <p v-if="repositories.length === 0" class="muted">
        Connect a repository first, under <RouterLink to="/repositories">Repositories</RouterLink>.
      </p>
      <WorkItemForm v-else :repositories="repositories" @created="onCreated" />
    </details>

    <p v-if="items === null" class="card empty" role="status">Loading work items.</p>
    <p v-else-if="items.length === 0" class="card empty">
      {{ state === 'open' ? 'No open work items.' : 'No work items yet.' }}
    </p>

    <ul v-else class="rows">
      <li v-for="item in items" :key="item.id">
        <div class="row spread">
          <RouterLink class="title" :to="`/work/${item.id}`">{{ item.title }}</RouterLink>
          <span class="row">
            <span v-if="item.paused" class="badge warn">Paused</span>
            <span class="badge" :class="phaseTone(item.phase)">{{ statusText(item) }}</span>
          </span>
        </div>
        <div class="meta">
          <span>{{ item.repository_name }}</span>
          <span v-if="item.priority !== 1">{{ priorityLabel(item.priority) }} priority</span>
          <span class="num">{{ item.rework_rounds }} rework {{ item.rework_rounds === 1 ? 'round' : 'rounds' }}</span>
          <span class="num">{{ formatCost(item.usage.estimated_cost_usd) }}</span>
          <span class="num">{{ formatTokens(totalTokens(item.usage)) }} tokens</span>
          <a v-if="item.pr_url" :href="item.pr_url" target="_blank" rel="noopener noreferrer"
            >Pull request #{{ item.pr_number }}</a
          >
          <span v-else>No pull request yet</span>
          <span>created {{ formatRelative(item.created_at) }}</span>
        </div>
      </li>
    </ul>

    <p v-if="state === 'all' && items && items.length >= 200" class="muted small">
      The list shows the newest 200 work items.
    </p>
  </div>
</template>
