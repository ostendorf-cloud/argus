<script setup lang="ts">
import { computed, reactive, ref } from 'vue'
import { api } from '../api/client'
import type { ADR, ADRProposal, Repository } from '../api/types'
import { t } from '../i18n'
import { MAX_ADR_TEXT, MAX_ADR_TITLE, proposalProblem } from '../lib/adr'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'

// The form of a record. It creates one, promotes a decision, replaces an accepted record, or
// edits a proposed one. The text is Markdown and may be in the language of the owner: it
// never goes to GitHub.
const props = withDefaults(
  defineProps<{
    mode: 'create' | 'promote' | 'supersede' | 'edit'
    repositories: Repository[]
    initial: ADRProposal
    /** The scope to start with: a repository id, empty for global. */
    repositoryId?: string
    /** The scope of a replacing record is the scope of the old one. */
    lockScope?: boolean
    /** The decision a promoted record comes from. */
    decisionId?: string
    /** The record a new one replaces. */
    supersedesId?: string
    /** The record an edit changes. */
    adrId?: string
    /** Prefix of the element ids, so two forms on a page do not share ids. */
    idPrefix?: string
  }>(),
  { repositoryId: '', lockScope: false, decisionId: '', supersedesId: '', adrId: '', idPrefix: 'adr-form' },
)
const emit = defineEmits<{ saved: [adr: ADR]; cancel: [] }>()

const form = reactive({
  ...props.initial,
  repositoryId: props.repositoryId,
  status: 'accepted' as 'accepted' | 'proposed',
})
const busy = ref(false)
const tried = ref(false)

const problem = computed(() => proposalProblem(form))
const showsStatus = computed(() => props.mode === 'create' || props.mode === 'promote')
const scopeLocked = computed(() => props.lockScope || props.mode === 'edit')
const id = (name: string): string => `${props.idPrefix}-${name}`

async function submit(): Promise<void> {
  tried.value = true
  if (busy.value || problem.value !== null) return
  const text: ADRProposal = {
    title: form.title.trim(),
    context: form.context.trim(),
    decision: form.decision.trim(),
    consequences: form.consequences.trim(),
  }
  busy.value = true
  try {
    const saved =
      props.mode === 'edit'
        ? await api.patchAdr(props.adrId, text)
        : await api.addAdr({
            ...text,
            repository_id: form.repositoryId,
            status: props.mode === 'supersede' ? 'accepted' : form.status,
            ...(props.supersedesId ? { supersedes_id: props.supersedesId } : {}),
            ...(props.decisionId ? { decision_id: props.decisionId } : {}),
          })
    emit('saved', saved)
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
    <p class="muted small">{{ t('adr.form.localHint') }}</p>

    <div v-if="mode !== 'edit'" class="form-grid">
      <div class="field">
        <label :for="id('scope')">{{ t('adr.form.scope') }}</label>
        <select :id="id('scope')" v-model="form.repositoryId" :disabled="busy || scopeLocked">
          <option value="">{{ t('adr.scope.global') }}</option>
          <option v-for="repository in repositories" :key="repository.id" :value="repository.id">
            {{ repository.name }}
          </option>
        </select>
        <span class="hint">{{ t('adr.form.scopeHint') }}</span>
      </div>
      <div v-if="showsStatus" class="field">
        <label :for="id('status')">{{ t('adr.form.status') }}</label>
        <select :id="id('status')" v-model="form.status" :disabled="busy">
          <option value="accepted">{{ t('adr.status.accepted') }}</option>
          <option value="proposed">{{ t('adr.status.proposed') }}</option>
        </select>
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
      <textarea :id="id('context')" v-model="form.context" rows="4" :disabled="busy"></textarea>
      <span class="hint">{{ t('adr.form.contextHint') }}</span>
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
      <textarea :id="id('consequences')" v-model="form.consequences" rows="3" :disabled="busy"></textarea>
      <DictateButton v-model="form.consequences" :disabled="busy" quiet />
    </div>
    <p v-if="tried && problem === 'long'" class="form-error" role="alert">{{ t('adr.form.longProblem', { max: MAX_ADR_TEXT }) }}</p>

    <div class="row">
      <button type="submit" class="btn primary" data-test="adr-save" :disabled="busy">
        {{ mode === 'edit' ? t('adr.form.saveEdit') : mode === 'supersede' ? t('adr.form.saveSupersede') : t('adr.form.save') }}
      </button>
      <button type="button" class="btn" data-test="adr-cancel" :disabled="busy" @click="emit('cancel')">
        {{ t('action.cancel') }}
      </button>
    </div>
  </form>
</template>
