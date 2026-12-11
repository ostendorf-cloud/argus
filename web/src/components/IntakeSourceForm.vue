<script setup lang="ts">
// The form of an intake source, for a new one and for the settings of an existing one. The
// kind of an existing source does not change.
import { computed, reactive, ref } from 'vue'
import type { IntakeKind, IntakeMode, IntakeSource, NewIntakeSource, Repository } from '../api/types'
import { t } from '../i18n'

const props = defineProps<{
  repositories: Repository[]
  /** Set when the form edits a source. */
  source?: IntakeSource
  busy: boolean
}>()
const emit = defineEmits<{ save: [body: NewIntakeSource]; cancel: [] }>()

interface Draft {
  kind: IntakeKind
  name: string
  mode: IntakeMode
  repository_id: string
  label: string
  /** Ids of the chosen repositories. Empty means all. */
  chosen: string[]
  other_authors: boolean
}

const draft = reactive<Draft>({
  kind: props.source?.kind ?? 'api',
  name: props.source?.name ?? '',
  mode: props.source?.mode ?? 'inbox',
  repository_id: props.source?.repository_id ?? props.repositories[0]?.id ?? '',
  label: props.source?.github?.label ?? '',
  chosen: [...(props.source?.github?.repositories ?? [])],
  other_authors: props.source?.github?.other_authors ?? false,
})
const editing = computed(() => props.source !== undefined)
// The mode auto never takes the issues of strangers: their text would start a plan unseen.
const strangersBlockAuto = computed(() => draft.kind === 'github_issues' && draft.other_authors)
const tried = ref(false)

const problem = computed(() => {
  if (draft.name.trim() === '') return t('intake.form.nameRequired')
  if (draft.kind === 'api' && draft.repository_id === '') return t('intake.form.repositoryRequired')
  if (draft.kind === 'github_issues' && draft.label.trim() === '') return t('intake.form.labelRequired')
  if (draft.mode === 'auto' && strangersBlockAuto.value) return t('intake.form.autoBlocked')
  return ''
})

function submit(): void {
  tried.value = true
  if (problem.value !== '') return
  const body: NewIntakeSource = { kind: draft.kind, name: draft.name.trim(), mode: draft.mode }
  if (draft.kind === 'api') body.repository_id = draft.repository_id
  else {
    body.github = { label: draft.label.trim(), repositories: [...draft.chosen], other_authors: draft.other_authors }
  }
  emit('save', body)
}

function toggle(id: string, on: boolean): void {
  draft.chosen = on ? [...draft.chosen, id] : draft.chosen.filter((entry) => entry !== id)
}
</script>

<template>
  <form class="stack form" novalidate data-test="source-form" @submit.prevent="submit">
    <div v-if="!editing" class="field">
      <label for="intake-kind">{{ t('intake.form.kindLabel') }}</label>
      <select id="intake-kind" v-model="draft.kind" data-test="source-kind">
        <option value="api">{{ t('intake.kind.api') }}</option>
        <option value="github_issues">{{ t('intake.kind.github_issues') }}</option>
      </select>
      <span class="hint">{{ draft.kind === 'api' ? t('intake.form.kindHelpApi') : t('intake.form.kindHelpGitHub') }}</span>
    </div>

    <div class="field">
      <label for="intake-name">{{ t('intake.form.nameLabel') }}</label>
      <input
        id="intake-name"
        v-model="draft.name"
        type="text"
        maxlength="80"
        autocomplete="off"
        data-test="source-name"
      />
    </div>

    <div class="field">
      <label for="intake-mode">{{ t('intake.form.modeLabel') }}</label>
      <select id="intake-mode" v-model="draft.mode" data-test="source-mode">
        <option value="inbox">{{ t('intake.mode.inbox') }}</option>
        <option value="auto" :disabled="strangersBlockAuto">{{ t('intake.mode.auto') }}</option>
      </select>
      <span v-if="strangersBlockAuto" class="hint" data-test="auto-blocked">{{ t('intake.form.autoBlocked') }}</span>
      <span class="hint">{{ t('intake.form.modeHelp') }}</span>
      <span v-if="draft.mode === 'auto'" class="hint warn-text" data-test="auto-warning">{{ t('intake.form.autoWarning') }}</span>
    </div>

    <div v-if="draft.kind === 'api'" class="field">
      <label for="intake-repository">{{ t('intake.form.repositoryLabel') }}</label>
      <select id="intake-repository" v-model="draft.repository_id" data-test="source-repository">
        <option v-for="repository in repositories" :key="repository.id" :value="repository.id">{{ repository.name }}</option>
      </select>
      <span class="hint">{{ t('intake.form.repositoryHelp') }}</span>
    </div>

    <template v-else>
      <div class="field">
        <label for="intake-label">{{ t('intake.form.labelLabel') }}</label>
        <input
          id="intake-label"
          v-model="draft.label"
          type="text"
          maxlength="100"
          autocomplete="off"
          spellcheck="false"
          data-test="source-label"
        />
        <span class="hint">{{ t('intake.form.labelHelp') }}</span>
      </div>

      <fieldset class="field repos">
        <legend class="label">{{ t('intake.form.reposLabel') }}</legend>
        <span class="hint">{{ t('intake.form.reposHelp') }}</span>
        <label v-for="repository in repositories" :key="repository.id" class="check-label">
          <input
            type="checkbox"
            :checked="draft.chosen.includes(repository.id)"
            :data-test="`source-repo-${repository.name}`"
            @change="toggle(repository.id, ($event.target as HTMLInputElement).checked)"
          />
          {{ repository.name }}
        </label>
      </fieldset>

      <div class="field">
        <label class="check-label">
          <input v-model="draft.other_authors" type="checkbox" :disabled="draft.mode === 'auto'" data-test="source-authors" />
          {{ t('intake.form.authorsLabel') }}
        </label>
        <span class="hint">{{ t('intake.form.authorsHelp') }}</span>
        <span v-if="draft.mode === 'auto'" class="hint" data-test="authors-blocked">{{ t('intake.form.authorsBlocked') }}</span>
      </div>
    </template>

    <p v-if="tried && problem" class="form-error" role="alert" data-test="source-problem">{{ problem }}</p>
    <div class="row form-actions">
      <button type="button" class="btn" :disabled="busy" @click="emit('cancel')">{{ t('action.cancel') }}</button>
      <button type="submit" class="btn primary" :disabled="busy" data-test="source-save">{{ t('action.save') }}</button>
    </div>
  </form>
</template>

<style scoped>
.repos {
  border: 0;
  padding: 0;
  margin: 0;
  display: grid;
  gap: var(--s2);
}

.warn-text {
  color: var(--warn-text);
}
</style>
