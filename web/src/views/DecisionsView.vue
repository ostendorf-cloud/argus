<script setup lang="ts">
import { onBeforeUnmount, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Decision } from '../api/types'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const q = ref('')
const decisions = ref<Decision[] | null>(null)
let debounce: ReturnType<typeof setTimeout> | null = null

async function load(): Promise<void> {
  const wanted = q.value.trim()
  try {
    const result = await api.decisions(wanted)
    if (wanted !== q.value.trim()) return
    decisions.value = result
  } catch (cause) {
    reportError(cause)
  }
}

usePolling(load)

function searchNow(): void {
  if (debounce) clearTimeout(debounce)
  debounce = null
  void load()
}

watch(q, () => {
  if (debounce) clearTimeout(debounce)
  debounce = setTimeout(searchNow, 300)
})

onBeforeUnmount(() => {
  if (debounce) clearTimeout(debounce)
})
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>Decisions</h1>
    </div>

    <form class="field" role="search" @submit.prevent="searchNow">
      <label for="decision-q">Search questions and answers</label>
      <input id="decision-q" v-model="q" type="search" autocomplete="off" />
    </form>

    <p v-if="decisions === null" class="card empty" role="status">Loading decisions.</p>
    <p v-else-if="decisions.length === 0" class="card empty">
      {{ q.trim() === '' ? 'No decision is recorded yet.' : 'No decision matches the search.' }}
    </p>

    <ul v-else class="rows">
      <li v-for="decision in decisions" :key="decision.id">
        <div class="meta">
          <span>{{ decision.repository_name }}</span>
          <time :datetime="decision.decided_at">{{ formatDateTime(decision.decided_at) }}</time>
          <RouterLink v-if="decision.work_item_id" :to="`/work/${decision.work_item_id}`">Work item</RouterLink>
        </div>
        <p class="prewrap question">{{ decision.question }}</p>
        <p class="prewrap answer">{{ decision.answer }}</p>
      </li>
    </ul>

    <p v-if="decisions && decisions.length >= 100" class="muted small">
      The list shows the newest 100 matches.
    </p>
  </div>
</template>

<style scoped>
.question {
  font-weight: 600;
}

.answer {
  padding-left: 12px;
  border-left: 3px solid var(--border-strong);
}
</style>
