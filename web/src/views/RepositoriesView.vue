<script setup lang="ts">
import { reactive, ref } from 'vue'
import { api } from '../api/client'
import type { Repository } from '../api/types'
import ConceptEditor from '../components/ConceptEditor.vue'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const repositories = ref<Repository[] | null>(null)
const openConcepts = reactive(new Set<string>())
const form = reactive({ name: '', default_branch: '' })
const busy = ref(false)
const problem = ref('')

async function load(): Promise<void> {
  try {
    repositories.value = await api.repositories()
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)

async function add(): Promise<void> {
  problem.value = ''
  const name = form.name.trim()
  if (!/^[^/\s]+\/[^/\s]+$/.test(name)) {
    problem.value = 'The name has the form owner/repo.'
    return
  }
  busy.value = true
  try {
    await api.addRepository({ name, default_branch: form.default_branch.trim() })
    form.name = ''
    form.default_branch = ''
    await refresh()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function setPaused(repository: Repository, event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  try {
    const updated = await api.patchRepository(repository.id, { paused: wanted })
    repository.paused = updated.paused
  } catch (cause) {
    input.checked = !wanted
    reportError(cause)
  }
}

function toggleConcept(id: string): void {
  if (openConcepts.has(id)) openConcepts.delete(id)
  else openConcepts.add(id)
}
</script>

<template>
  <div class="page">
    <div class="page-head">
      <h1>Repositories</h1>
    </div>

    <form class="card stack" novalidate @submit.prevent="add">
      <h2>Add repository</h2>
      <div class="form-grid">
        <div class="field">
          <label for="repo-name">Name</label>
          <input
            id="repo-name"
            v-model="form.name"
            type="text"
            placeholder="owner/repo"
            autocapitalize="off"
            autocomplete="off"
            spellcheck="false"
            required
            :disabled="busy"
          />
        </div>
        <div class="field">
          <label for="repo-branch">Default branch</label>
          <input
            id="repo-branch"
            v-model="form.default_branch"
            type="text"
            placeholder="main"
            autocapitalize="off"
            autocomplete="off"
            spellcheck="false"
            :disabled="busy"
          />
        </div>
      </div>
      <p v-if="problem !== ''" class="problem" role="alert">{{ problem }}</p>
      <div class="row">
        <button type="submit" class="btn primary" :disabled="busy">Add repository</button>
      </div>
    </form>

    <p v-if="repositories === null" class="card empty" role="status">Loading repositories.</p>
    <p v-else-if="repositories.length === 0" class="card empty">No repository is connected yet.</p>

    <ul v-else class="rows">
      <li v-for="repository in repositories" :key="repository.id">
        <div class="row spread">
          <span class="title">{{ repository.name }}</span>
          <label class="switch">
            <input
              type="checkbox"
              role="switch"
              :checked="repository.paused"
              @change="setPaused(repository, $event)"
            />
            <span>Paused</span>
          </label>
        </div>
        <div class="meta">
          <span>default branch <span class="mono">{{ repository.default_branch }}</span></span>
          <span>
            {{
              repository.concept_updated_at
                ? `concept saved ${formatDateTime(repository.concept_updated_at)}`
                : 'no concept document'
            }}
          </span>
          <span>added {{ formatDateTime(repository.created_at) }}</span>
        </div>
        <div class="row">
          <button
            type="button"
            class="btn small"
            :aria-expanded="openConcepts.has(repository.id)"
            @click="toggleConcept(repository.id)"
          >
            {{ openConcepts.has(repository.id) ? 'Close concept' : 'Edit concept' }}
          </button>
        </div>
        <ConceptEditor
          v-if="openConcepts.has(repository.id)"
          :repository-id="repository.id"
          @saved="refresh"
        />
      </li>
    </ul>
  </div>
</template>

<style scoped>
.problem {
  color: var(--bad-text);
  background: var(--bad-bg);
  padding: 8px 10px;
  border-radius: 6px;
}
</style>
