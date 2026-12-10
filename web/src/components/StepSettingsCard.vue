<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { StepSetting } from '../api/types'
import { t, type MessageKey } from '../i18n'
import { EFFORTS, MODEL_SUGGESTIONS, stepsChanged, validModel } from '../lib/model'
import { stepLabel } from '../lib/status'
import { reportError } from '../state'

// The server holds the truth. saved is what it last answered, rows is what is being edited.
const saved = ref<StepSetting[] | null>(null)
const rows = ref<StepSetting[]>([])
const busy = ref(false)

const helpKeys: Record<string, MessageKey> = {
  plan: 'pipeline.help.plan',
  implement: 'pipeline.help.implement',
  rework: 'pipeline.help.rework',
  review: 'pipeline.help.review',
  learnings: 'pipeline.help.learnings',
}

function adopt(steps: StepSetting[]): void {
  saved.value = steps.map((s) => ({ ...s }))
  rows.value = steps.map((s) => ({ ...s }))
}

onMounted(async () => {
  try {
    adopt((await api.stepSettings()).steps)
  } catch (cause) {
    reportError(cause)
  }
})

const dirty = computed(() => saved.value !== null && stepsChanged(rows.value, saved.value))
const invalid = computed(() => rows.value.some((r) => !validModel(r.model.trim())))

async function save(): Promise<void> {
  if (busy.value || invalid.value) return
  busy.value = true
  try {
    const steps = rows.value.map((r) => ({ ...r, model: r.model.trim() }))
    adopt((await api.putStepSettings({ steps })).steps)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

function reset(): void {
  if (saved.value) adopt(saved.value)
}
</script>

<template>
  <section class="card stack" aria-labelledby="settings-pipeline" data-test="settings-pipeline">
    <h2 id="settings-pipeline">{{ t('pipeline.title') }}</h2>
    <p class="muted">{{ t('pipeline.text') }}</p>
    <datalist id="model-suggestions">
      <option v-for="m in MODEL_SUGGESTIONS" :key="m" :value="m" />
    </datalist>
    <form v-if="saved !== null" class="stack" novalidate @submit.prevent="save">
      <fieldset v-for="row in rows" :key="row.step" class="step stack" :data-test="`step-${row.step}`">
        <legend>{{ stepLabel(row.step) }}</legend>
        <div class="pair">
          <div class="field">
            <label :for="`model-${row.step}`">{{ t('pipeline.model') }}</label>
            <input
              :id="`model-${row.step}`"
              v-model="row.model"
              type="text"
              list="model-suggestions"
              autocapitalize="off"
              autocomplete="off"
              spellcheck="false"
              maxlength="64"
              :aria-invalid="validModel(row.model.trim()) ? 'false' : 'true'"
              :disabled="busy"
              :data-test="`model-${row.step}`"
            />
          </div>
          <div class="field">
            <label :for="`effort-${row.step}`">{{ t('pipeline.effort') }}</label>
            <select :id="`effort-${row.step}`" v-model="row.effort" :disabled="busy" :data-test="`effort-${row.step}`">
              <option v-for="e in EFFORTS" :key="e" :value="e">{{ e }}</option>
            </select>
          </div>
        </div>
        <p class="muted small">{{ t(helpKeys[row.step] ?? 'pipeline.help.plan') }}</p>
      </fieldset>
      <p v-if="invalid" class="form-error" role="alert">{{ t('pipeline.invalidModel') }}</p>
      <p class="muted small">{{ t('pipeline.footnote') }}</p>
      <div class="row form-actions">
        <button type="button" class="btn" data-test="pipeline-reset" :disabled="busy || !dirty" @click="reset">
          {{ t('action.cancel') }}
        </button>
        <button type="submit" class="btn primary" data-test="pipeline-save" :disabled="busy || !dirty || invalid">
          {{ t('action.save') }}
        </button>
      </div>
    </form>
  </section>
</template>

<style scoped>
.step {
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  padding: var(--s3);
  margin: 0;
  min-width: 0;
}

.step legend {
  padding: 0 var(--s2);
  font-weight: 600;
}

.pair {
  display: grid;
  gap: var(--s3);
  grid-template-columns: minmax(0, 2fr) minmax(0, 1fr);
}

@media (max-width: 520px) {
  .pair {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
