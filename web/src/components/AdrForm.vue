<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { ADRProposal, DecisionRecordCreated, Repository } from '../api/types'
import { t } from '../i18n'
import { MAX_ADR_TEXT, MAX_ADR_TITLE, proposalProblem } from '../lib/adr'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'

// The form of a new record. It makes a work item that adds the record as a file to the
// repository, so the text is Markdown in English. It creates a record, promotes a decision
// or replaces an accepted record.
const props = withDefaults(
  defineProps<{
    mode: 'create' | 'promote' | 'supersede'
    repositories: Repository[]
    initial: ADRProposal
    /** The scope to start with: a repository id, empty for global. */
    repositoryId?: string
    /** The scope of a replacing record is the scope of the old one. */
    lockScope?: boolean
    /** The decision a promoted record comes from. */
    decisionId?: string
    /** The number of the accepted record that a new one replaces. */
    supersedesNumber?: number
    /** Prefix of the element ids, so two forms on a page do not share ids. */
    idPrefix?: string
  }>(),
  { repositoryId: '', lockScope: false, decisionId: '', supersedesNumber: 0, idPrefix: 'adr-form' },
)
const emit = defineEmits<{ saved: [created: DecisionRecordCreated]; cancel: [] }>()

const form = reactive({
  ...props.initial,
  repositoryId: props.repositoryId,
})
const busy = ref(false)
const tried = ref(false)

const problem = computed(() => proposalProblem(form))
const id = (name: string): string => `${props.idPrefix}-${name}`

async function submit(): Promise<void> {
  tried.value = true
  if (busy.value || problem.value !== null) return
  busy.value = true
  try {
    const created = await api.addDecisionRecord({
      title: form.title.trim(),
      context: form.context.trim(),
      decision: form.decision.trim(),
      consequences: form.consequences.trim(),
      ...(form.repositoryId === '' ? { scope: 'global' as const } : { repository_id: form.repositoryId }),
      ...(props.supersedesNumber > 0 ? { supersedes: props.supersedesNumber } : {}),
      ...(props.decisionId ? { decision_id: props.decisionId } : {}),
    })
    emit('saved', created)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack adr-form" data-test="adr-form" novalidate @submit.prevent="submit">
    <p v-if="mode === 'promote'" class="muted small">{{ t('adr.form.promoteHint') }}</p>
    <p v-else-if="mode === 'supersede'" class="muted small">{{ t('adr.form.supersedeHint') }}</p>
    <p class="muted small">{{ t('adr.form.fileHint') }}</p>

    <div class="form-grid">
      <div class="field">
        <label :for="id('scope')">{{ t('adr.form.scope') }}</label>
        <select :id="id('scope')" v-model="form.repositoryId" :disabled="busy || lockScope">
          <option value="">{{ t('adr.scope.global') }}</option>
          <option v-for="repository in repositories" :key="repository.id" :value="repository.id">
            {{ repository.name }}
          </option>
        </select>
        <span class="hint">{{ t('adr.form.scopeHint') }}</span>
      </div>
    </div>

    <div class="field">
      <label :for="id('title')">{{ t('adr.title') }}</label>
      <input
        :id="id('title')"
        v-model="form.title"
        type="text"
        :maxlength="MAX_ADR_TITLE"
        autocomplete="off"
        :disabled="busy"
        :aria-invalid="tried && problem === 'title'"
      />
      <span v-if="tried && problem === 'title'" class="form-error" role="alert">{{ t('adr.form.titleProblem', { max: MAX_ADR_TITLE }) }}</span>
    </div>
    <div class="field">
      <label :for="id('context')">{{ t('adr.context') }}</label>
      <textarea :id="id('context')" v-model="form.context" rows="4" :disabled="busy" :aria-invalid="tried && problem === 'context'"></textarea>
      <span class="hint">{{ t('adr.form.contextHint') }}</span>
      <span v-if="tried && problem === 'context'" class="form-error" role="alert">{{ t('adr.form.contextProblem') }}</span>
      <DictateButton v-model="form.context" :disabled="busy" quiet />
    </div>
    <div class="field">
      <label :for="id('decision')">{{ t('adr.decision') }}</label>
      <textarea
        :id="id('decision')"
        v-model="form.decision"
        rows="4"
        :disabled="busy"
        :aria-invalid="tried && problem === 'decision'"
      ></textarea>
      <span v-if="tried && problem === 'decision'" class="form-error" role="alert">{{ t('adr.form.decisionProblem') }}</span>
      <DictateButton v-model="form.decision" :disabled="busy" quiet />
    </div>
    <div class="field">
      <label :for="id('consequences')">{{ t('adr.consequences') }}</label>
      <textarea
        :id="id('consequences')"
        v-model="form.consequences"
        rows="3"
        :disabled="busy"
        :aria-invalid="tried && problem === 'consequences'"
      ></textarea>
      <span v-if="tried && problem === 'consequences'" class="form-error" role="alert">{{ t('adr.form.consequencesProblem') }}</span>
      <DictateButton v-model="form.consequences" :disabled="busy" quiet />
    </div>
    <p v-if="tried && problem === 'long'" class="form-error" role="alert">{{ t('adr.form.longProblem', { max: MAX_ADR_TEXT }) }}</p>
    <p v-if="tried && problem === 'heading'" class="form-error" role="alert">{{ t('adr.form.headingProblem') }}</p>

    <div class="row">
      <button type="submit" class="btn primary" data-test="adr-save" :disabled="busy">
        {{ mode === 'supersede' ? t('adr.form.saveSupersede') : t('adr.form.save') }}
      </button>
      <button type="button" class="btn" data-test="adr-cancel" :disabled="busy" @click="emit('cancel')">
        {{ t('action.cancel') }}
      </button>
    </div>
  </form>
</template>
