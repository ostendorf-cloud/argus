<script setup lang="ts">
import { reactive, ref } from 'vue'
import { api } from '../api/client'
import type { Repository } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import ConceptEditor from '../components/ConceptEditor.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

const repositories = ref<Repository[] | null>(null)
const form = reactive({ name: '', default_branch: '' })
const formOpen = ref(false)
const busy = ref(false)
const problem = ref('')
const conceptOf = ref<Repository | null>(null)
const conceptDirty = ref(false)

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
    formOpen.value = false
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

function openConcept(repository: Repository): void {
  conceptDirty.value = false
  conceptOf.value = repository
}

function closeConcept(): void {
  if (conceptDirty.value && !window.confirm('Discard the unsaved changes of the concept?')) return
  conceptOf.value = null
  conceptDirty.value = false
}
</script>

<template>
  <PageHeader title="Repositories" description="The repositories Argus works in, each with its concept document.">
    <template #actions>
      <button type="button" class="btn primary" data-test="add-repository" @click="formOpen = true">
        <AppIcon name="plus" :size="18" />
        Add repository
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <SkeletonList v-if="repositories === null" :rows="3" label="Loading repositories" />

    <EmptyState
      v-else-if="repositories.length === 0"
      icon="repositories"
      title="No repository is connected"
      hint="Connect a repository, then add work for it."
    >
      <button type="button" class="btn primary" @click="formOpen = true">Add repository</button>
    </EmptyState>

    <div v-else class="table-card">
      <table class="data">
        <thead>
          <tr>
            <th scope="col">Repository</th>
            <th scope="col" class="fit">Default branch</th>
            <th scope="col" class="fit">Concept</th>
            <th scope="col" class="fit">Added</th>
            <th scope="col" class="fit">Paused</th>
            <th scope="col" class="fit"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="repository in repositories" :key="repository.id">
            <th scope="row"><span class="primary">{{ repository.name }}</span></th>
            <td data-label="Default branch"><span class="mono">{{ repository.default_branch }}</span></td>
            <td data-label="Concept" class="nowrap">
              <template v-if="repository.concept_updated_at">Saved {{ formatDateTime(repository.concept_updated_at) }}</template>
              <span v-else class="muted">None yet</span>
            </td>
            <td data-label="Added" class="nowrap muted">{{ formatDateTime(repository.created_at) }}</td>
            <td data-label="Paused">
              <label class="switch">
                <input
                  type="checkbox"
                  role="switch"
                  :checked="repository.paused"
                  :aria-label="`Pause ${repository.name}`"
                  @change="setPaused(repository, $event)"
                />
                <span aria-hidden="true">{{ repository.paused ? 'Paused' : 'Active' }}</span>
              </label>
            </td>
            <td class="right nowrap">
              <button type="button" class="btn small" @click="openConcept(repository)">Edit concept</button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <ModalDialog :open="formOpen" label="Add repository" @close="formOpen = false">
    <form class="stack" novalidate @submit.prevent="add">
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
        <span class="hint">The repository on GitHub, as owner/repo.</span>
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
        <span class="hint">Empty means main.</span>
      </div>
      <p v-if="problem !== ''" class="form-error" role="alert">{{ problem }}</p>
      <div class="row">
        <button type="submit" class="btn primary" :disabled="busy">Add repository</button>
        <button type="button" class="btn" :disabled="busy" @click="formOpen = false">Cancel</button>
      </div>
    </form>
  </ModalDialog>

  <ModalDialog
    :open="conceptOf !== null"
    :label="conceptOf ? `Concept of ${conceptOf.name}` : 'Concept'"
    wide
    @close="closeConcept"
  >
    <ConceptEditor
      v-if="conceptOf"
      :key="conceptOf.id"
      :repository-id="conceptOf.id"
      @saved="refresh"
      @dirty="conceptDirty = $event"
    />
  </ModalDialog>
</template>
