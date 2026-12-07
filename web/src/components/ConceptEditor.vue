<script setup lang="ts">
// The editor of a concept document: the Markdown source and a live preview, side by side
// on a wide screen and one at a time on a narrow one.
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Concept } from '../api/types'
import { t } from '../i18n'
import { reportError } from '../state'
import MarkdownText from './MarkdownText.vue'

const props = defineProps<{ repositoryId: string; concept: Concept }>()
const emit = defineEmits<{ saved: [concept: Concept]; cancel: []; dirty: [value: boolean] }>()

const text = ref(props.concept.text)
const busy = ref(false)
const mode = ref<'edit' | 'preview'>('edit')

const dirty = computed(() => text.value !== props.concept.text)
const fieldId = computed(() => `concept-${props.repositoryId}`)

// The view around the editor asks before it throws unsaved text away.
watch(dirty, (value) => emit('dirty', value))

async function save(): Promise<void> {
  busy.value = true
  try {
    const saved = await api.putConcept(props.repositoryId, {
      text: text.value,
      updated_at: props.concept.updated_at,
    })
    emit('dirty', false)
    emit('saved', saved)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="stack editor">
    <div class="row spread">
      <div class="segmented narrow-only" role="group" :aria-label="t('concept.editorMode')">
        <button type="button" :aria-pressed="mode === 'edit'" @click="mode = 'edit'">
          {{ t('concept.modeEdit') }}
        </button>
        <button type="button" :aria-pressed="mode === 'preview'" @click="mode = 'preview'">
          {{ t('concept.modePreview') }}
        </button>
      </div>
      <span v-if="dirty" class="small"><strong>{{ t('concept.unsaved') }}</strong></span>
    </div>

    <div class="panes" :data-mode="mode">
      <div class="field pane-edit">
        <label :for="fieldId">{{ t('concept.sourceLabel') }}</label>
        <textarea :id="fieldId" v-model="text" class="code" rows="20" :disabled="busy"></textarea>
      </div>
      <div class="field pane-preview">
        <span class="label">{{ t('concept.modePreview') }}</span>
        <div class="preview">
          <MarkdownText v-if="text.trim() !== ''" :source="text" prose />
          <p v-else class="muted">{{ t('concept.previewEmpty') }}</p>
        </div>
      </div>
    </div>

    <div class="row">
      <button type="button" class="btn primary" :disabled="busy || !dirty" data-test="concept-save" @click="save">
        {{ t('concept.save') }}
      </button>
      <button type="button" class="btn" :disabled="busy" data-test="concept-cancel" @click="emit('cancel')">
        {{ t('action.cancel') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.editor {
  gap: var(--s4);
}

.panes {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--s5);
  align-items: stretch;
}

/* The label takes its own height, the box below it the rest, in both panes alike. */
.panes .field {
  grid-template-rows: auto 1fr;
}

.pane-edit textarea {
  height: 100%;
  min-height: 60dvh;
}

.preview {
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: var(--s5);
  min-height: 60dvh;
  max-height: 76dvh;
  overflow: auto;
  background: var(--surface);
}

.narrow-only {
  display: none;
}

/* Narrow: one pane at a time, chosen with the mode buttons. */
@media (max-width: 1099px) {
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
