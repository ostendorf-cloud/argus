<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { api } from '../api/client'
import { formatDateTime } from '../lib/format'
import { reportError } from '../state'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ repositoryId: string }>()
const emit = defineEmits<{ saved: []; dirty: [value: boolean] }>()

const text = ref('')
const savedText = ref('')
const updatedAt = ref<string | null>(null)
const loaded = ref(false)
const busy = ref(false)
const mode = ref<'edit' | 'preview'>('edit')

const dirty = computed(() => text.value !== savedText.value)
const fieldId = computed(() => `concept-${props.repositoryId}`)

// The view around the editor asks before it throws unsaved text away.
watch(dirty, (value) => emit('dirty', value))

async function load(): Promise<void> {
  try {
    const concept = await api.concept(props.repositoryId)
    text.value = concept.text
    savedText.value = concept.text
    updatedAt.value = concept.updated_at
    loaded.value = true
  } catch (cause) {
    reportError(cause)
  }
}

onMounted(load)

async function save(): Promise<void> {
  busy.value = true
  try {
    const concept = await api.putConcept(props.repositoryId, {
      text: text.value,
      updated_at: updatedAt.value,
    })
    text.value = concept.text
    savedText.value = concept.text
    updatedAt.value = concept.updated_at
    emit('saved')
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="stack">
    <p v-if="!loaded" class="muted" role="status">Loading the concept document.</p>
    <template v-else>
      <div class="row spread">
        <div class="segmented narrow-only" role="group" aria-label="Editor mode">
          <button type="button" :aria-pressed="mode === 'edit'" @click="mode = 'edit'">Edit</button>
          <button type="button" :aria-pressed="mode === 'preview'" @click="mode = 'preview'">Preview</button>
        </div>
        <span class="muted small">
          {{ updatedAt ? `Saved ${formatDateTime(updatedAt)}` : 'Never saved' }}
          <strong v-if="dirty">, unsaved changes</strong>
        </span>
      </div>

      <div class="panes" :data-mode="mode">
        <div class="field pane-edit">
          <label :for="fieldId">Concept document, Markdown</label>
          <textarea :id="fieldId" v-model="text" class="code" rows="16" :disabled="busy"></textarea>
        </div>
        <div class="field pane-preview">
          <span class="label">Preview</span>
          <div class="preview">
            <MarkdownText v-if="text.trim() !== ''" :source="text" />
            <p v-else class="muted">Nothing to preview.</p>
          </div>
        </div>
      </div>

      <div class="row">
        <button type="button" class="btn primary" :disabled="busy || !dirty" @click="save">
          Save concept
        </button>
        <button type="button" class="btn" :disabled="busy || !dirty" @click="text = savedText">
          Discard changes
        </button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.panes {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--gap);
  align-items: stretch;
}

/* The label takes its own height, the box below it the rest, in both panes alike. */
.panes .field {
  grid-template-rows: auto 1fr;
}

.pane-edit textarea {
  height: 100%;
  min-height: 320px;
}

.preview {
  border: 1px solid var(--border);
  border-radius: 6px;
  padding: 10px 12px;
  min-height: 320px;
  max-height: 70vh;
  overflow: auto;
}

.narrow-only {
  display: none;
}

/* Phone: one pane at a time, chosen with the mode buttons. */
@media (max-width: 760px) {
  .narrow-only {
    display: inline-flex;
  }

  .panes {
    grid-template-columns: 1fr;
  }

  .panes[data-mode='edit'] .pane-preview,
  .panes[data-mode='preview'] .pane-edit {
    display: none;
  }
}
</style>
