<script setup lang="ts">
// One step of the pipeline editor. The fields follow the kind of the step: a fixed step that
// runs no session has an id only, a fixed step with a session adds a model, an effort and extra
// instructions, an own step has a brief, access and result instead of instructions. The problems
// of the server stand next to the field they belong to. The component holds no state: it
// reports each change and the page owns the form.
import { computed } from 'vue'
import type { PipelineStep } from '../api/types'
import { t, type MessageKey } from '../i18n'
import { EFFORTS, MODEL_SUGGESTIONS, validModel } from '../lib/model'
import { runsSession, STEP_ID_PATTERN, type PipelineKind } from '../lib/pipelineEdit'

const props = defineProps<{
  step: PipelineStep
  /** The key of the step in the list, for the ids of the fields. */
  fieldKey: number
  index: number
  pipelineKind: PipelineKind
  canUp: boolean
  canDown: boolean
  canRemove: boolean
  /** The problems of the server by field name inside the step: id, model, and "" for the whole step. */
  problems: Map<string, string[]>
  disabled: boolean
}>()

const emit = defineEmits<{ change: [patch: Partial<PipelineStep>]; up: []; down: []; remove: [] }>()

const own = computed(() => props.step.kind === 'session')
const session = computed(() => runsSession(props.step.kind))

const kindLabel = computed(() => t(`pipelines.step.kind.${props.step.kind}` as MessageKey))

const idOf = (field: string): string => `step-${props.fieldKey}-${field}`
const errorOf = (field: string): string[] => props.problems.get(field) ?? []

const idInvalid = computed(() => props.step.id !== '' && !STEP_ID_PATTERN.test(props.step.id))
const modelInvalid = computed(() => (props.step.model ?? '') !== '' && !validModel((props.step.model ?? '').trim()))

function input(field: keyof PipelineStep, event: Event): void {
  const target = event.target as HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement
  emit('change', { [field]: target.value })
}

function describedBy(field: string): string | undefined {
  return errorOf(field).length > 0 ? `${idOf(field)}-error` : undefined
}
</script>

<template>
  <fieldset class="step stack" :disabled="disabled" :data-test="`edit-step-${index}`">
    <legend class="legend">
      <span class="num">{{ t('pipelines.step.number', { number: index + 1 }) }}</span>
      <span class="badge" data-test="edit-step-kind">{{ kindLabel }}</span>
      <span v-if="!canRemove" class="muted small" data-test="edit-step-fixed">{{ t('pipelines.editor.fixed') }}</span>
    </legend>

    <div class="tools btn-group">
      <button type="button" class="btn small" :disabled="!canUp" data-test="edit-step-up" @click="emit('up')">
        {{ t('pipelines.editor.moveUp') }}
      </button>
      <button type="button" class="btn small" :disabled="!canDown" data-test="edit-step-down" @click="emit('down')">
        {{ t('pipelines.editor.moveDown') }}
      </button>
      <button v-if="canRemove" type="button" class="btn small danger" data-test="edit-step-remove" @click="emit('remove')">
        {{ t('pipelines.editor.remove') }}
      </button>
    </div>

    <div class="field">
      <label :for="idOf('id')">{{ t('pipelines.editor.stepId') }}</label>
      <input
        :id="idOf('id')"
        type="text"
        :value="step.id"
        autocapitalize="off"
        autocomplete="off"
        spellcheck="false"
        :aria-invalid="idInvalid || errorOf('id').length > 0 ? 'true' : 'false'"
        :aria-describedby="describedBy('id')"
        data-test="edit-step-id"
        @input="input('id', $event)"
      />
      <span class="hint">{{ t('pipelines.editor.stepIdHelp') }}</span>
      <span v-for="message in errorOf('id')" :id="`${idOf('id')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
        message
      }}</span>
    </div>

    <template v-if="session">
      <div class="pair">
        <div class="field">
          <label :for="idOf('model')">{{ t('pipelines.step.model') }}</label>
          <input
            :id="idOf('model')"
            type="text"
            list="pipeline-model-suggestions"
            :value="step.model ?? ''"
            :placeholder="t('pipelines.editor.workspaceSetting')"
            autocapitalize="off"
            autocomplete="off"
            spellcheck="false"
            maxlength="64"
            :aria-invalid="modelInvalid || errorOf('model').length > 0 ? 'true' : 'false'"
            :aria-describedby="describedBy('model')"
            data-test="edit-step-model"
            @input="input('model', $event)"
          />
          <span v-for="message in errorOf('model')" :id="`${idOf('model')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
            message
          }}</span>
        </div>
        <div class="field">
          <label :for="idOf('effort')">{{ t('pipelines.step.effort') }}</label>
          <select
            :id="idOf('effort')"
            :value="step.effort ?? ''"
            :aria-invalid="errorOf('effort').length > 0 ? 'true' : 'false'"
            :aria-describedby="describedBy('effort')"
            data-test="edit-step-effort"
            @change="input('effort', $event)"
          >
            <option value="">{{ t('pipelines.editor.workspaceSetting') }}</option>
            <option v-for="effort in EFFORTS" :key="effort" :value="effort">{{ effort }}</option>
          </select>
          <span v-for="message in errorOf('effort')" :id="`${idOf('effort')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
            message
          }}</span>
        </div>
      </div>
      <datalist id="pipeline-model-suggestions">
        <option v-for="m in MODEL_SUGGESTIONS" :key="m" :value="m" />
      </datalist>
    </template>

    <div v-if="session && !own" class="field">
      <label :for="idOf('instructions')">{{ t('pipelines.step.instructions') }}</label>
      <textarea
        :id="idOf('instructions')"
        :value="step.instructions ?? ''"
        rows="3"
        :aria-invalid="errorOf('instructions').length > 0 ? 'true' : 'false'"
        :aria-describedby="describedBy('instructions')"
        data-test="edit-step-instructions"
        @input="input('instructions', $event)"
      />
      <span class="hint">{{ t('pipelines.editor.instructionsHelp') }}</span>
      <span
        v-for="message in errorOf('instructions')"
        :id="`${idOf('instructions')}-error`"
        :key="message"
        class="form-error"
        role="alert"
        data-test="edit-error"
        >{{ message }}</span
      >
    </div>

    <template v-if="own">
      <div class="field">
        <label :for="idOf('brief')">{{ t('pipelines.step.brief') }}</label>
        <textarea
          :id="idOf('brief')"
          :value="step.brief ?? ''"
          rows="6"
          :aria-invalid="errorOf('brief').length > 0 ? 'true' : 'false'"
          :aria-describedby="describedBy('brief')"
          data-test="edit-step-brief"
          @input="input('brief', $event)"
        />
        <span class="hint">{{ t('pipelines.editor.briefHelp') }}</span>
        <span v-for="message in errorOf('brief')" :id="`${idOf('brief')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
          message
        }}</span>
      </div>
      <div class="pair">
        <div class="field">
          <label :for="idOf('access')">{{ t('pipelines.step.access') }}</label>
          <select
            :id="idOf('access')"
            :value="step.access ?? ''"
            :aria-invalid="errorOf('access').length > 0 ? 'true' : 'false'"
            :aria-describedby="describedBy('access')"
            data-test="edit-step-access"
            @change="input('access', $event)"
          >
            <option value="read">{{ t('pipelines.step.access.read') }}</option>
            <option value="write" :disabled="pipelineKind === 'refinement'">{{ t('pipelines.step.access.write') }}</option>
          </select>
          <span v-for="message in errorOf('access')" :id="`${idOf('access')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
            message
          }}</span>
        </div>
        <div class="field">
          <label :for="idOf('result')">{{ t('pipelines.step.result') }}</label>
          <select
            :id="idOf('result')"
            :value="step.result ?? ''"
            :aria-invalid="errorOf('result').length > 0 ? 'true' : 'false'"
            :aria-describedby="describedBy('result')"
            data-test="edit-step-result"
            @change="input('result', $event)"
          >
            <option value="blocking">{{ t('pipelines.step.result.blocking') }}</option>
            <option value="notes">{{ t('pipelines.step.result.notes') }}</option>
          </select>
          <span v-for="message in errorOf('result')" :id="`${idOf('result')}-error`" :key="message" class="form-error" role="alert" data-test="edit-error">{{
            message
          }}</span>
        </div>
      </div>
    </template>

    <span v-for="message in errorOf('')" :key="message" class="form-error" role="alert" data-test="edit-error">{{ message }}</span>
  </fieldset>
</template>

<style scoped>
.step {
  margin: 0;
  padding: var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  min-width: 0;
}

.legend {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
  padding: 0 var(--s2);
}

.num {
  font-weight: 650;
}

.tools {
  flex-wrap: wrap;
}

.pair {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: var(--s3);
}
</style>
