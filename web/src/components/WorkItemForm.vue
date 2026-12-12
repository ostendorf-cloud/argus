<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Limits, NewWorkItem, Repository, WorkItem } from '../api/types'
import { t, type MessageKey } from '../i18n'
import { branchName, commitTypes, maxSlug, minSlug, slugify, validSlug } from '../lib/branch'
import { splitLines } from '../lib/format'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'

const props = defineProps<{
  repositories: Repository[]
  /** A repository and a title to start with, for example from a link on another page. */
  initial?: { repository_id: string; title: string } | null
}>()
const emit = defineEmits<{ created: [item: WorkItem]; cancel: [] }>()

type LimitKey = keyof Limits

const limitFields: { key: LimitKey; label: MessageKey; hint: MessageKey }[] = [
  { key: 'max_changed_lines', label: 'limit.changedLines', hint: 'limit.changedLinesHint' },
  { key: 'max_context_tokens', label: 'limit.contextTokens', hint: 'limit.contextTokensHint' },
  { key: 'max_rework_rounds', label: 'limit.reworkRounds', hint: 'limit.reworkRoundsHint' },
  { key: 'max_attempts', label: 'limit.attempts', hint: 'limit.attemptsHint' },
  { key: 'max_ci_reruns', label: 'limit.ciReruns', hint: 'limit.ciRerunsHint' },
  { key: 'max_plan_rounds', label: 'limit.planRounds', hint: 'limit.planRoundsHint' },
]

function emptyLimits(): Record<LimitKey, number | ''> {
  return {
    max_changed_lines: '',
    max_context_tokens: '',
    max_rework_rounds: '',
    max_attempts: '',
    max_ci_reruns: '',
    max_plan_rounds: '',
  }
}

// By default the text is an idea and the plan step works it out. A finished plan skips
// that step and then needs its paths.
const form = reactive({
  repository_id: '',
  title: '',
  body: '',
  priority: 1,
  readySlice: false,
  // The type and the branch slug of a ready slice. An idea gets both from its plan.
  commitType: 'feat',
  branch: '',
  planned: '',
  generated: '',
  limits: emptyLimits(),
  // The names of the reference repositories of the plan, at most two. Only an idea has them.
  planRefs: [] as string[],
})
const maxPlanRefs = 2
const targetName = computed(() => props.repositories.find((repository) => repository.id === form.repository_id)?.name ?? '')
// The repositories that may still be added: not the target and not one that is chosen already.
const refCandidates = computed(() =>
  props.repositories.filter((repository) => repository.name !== targetName.value && !form.planRefs.includes(repository.name)),
)
// A change of the target drops a reference that now names the target itself.
watch(targetName, (name) => {
  form.planRefs = form.planRefs.filter((chosen) => chosen !== name)
})
function addPlanRef(event: Event): void {
  const select = event.target as HTMLSelectElement
  if (select.value !== '' && form.planRefs.length < maxPlanRefs) form.planRefs.push(select.value)
  select.value = ''
}
// The start values count only for a repository the list has, so a stale link opens a plain form.
watch(
  () => props.initial,
  (start) => {
    if (!start) return
    if (props.repositories.some((repository) => repository.id === start.repository_id)) {
      form.repository_id = start.repository_id
    }
    form.title = start.title
  },
  { immediate: true },
)
// With one repository there is nothing to choose, so the form starts with it.
if (form.repository_id === '' && props.repositories.length === 1) form.repository_id = props.repositories[0]!.id
const busy = ref(false)
const problem = ref('')

// The slug follows the title until the owner edits it.
const branchEdited = ref(false)
const derivedBranch = computed(() => slugify(form.title))
const branchSlug = computed(() => (branchEdited.value ? form.branch.trim() : derivedBranch.value))
const branchPreview = computed(() => (validSlug(branchSlug.value) ? branchName(form.commitType, branchSlug.value) : ''))

function editBranch(event: Event): void {
  form.branch = (event.target as HTMLInputElement).value
  branchEdited.value = true
}

// An empty limit field means zero, and zero means the default of the server.
function limitValue(key: LimitKey): number {
  const raw = form.limits[key]
  const value = typeof raw === 'number' ? raw : Number(raw)
  return Number.isFinite(value) && value > 0 ? Math.floor(value) : 0
}

function reset(): void {
  form.title = ''
  form.body = ''
  form.priority = 1
  form.readySlice = false
  form.commitType = 'feat'
  form.branch = ''
  branchEdited.value = false
  form.planned = ''
  form.generated = ''
  form.limits = emptyLimits()
  form.planRefs = []
}

async function submit(): Promise<void> {
  problem.value = ''
  if (form.repository_id === '') {
    problem.value = t('workForm.needRepository')
    return
  }
  if (form.title.trim() === '') {
    problem.value = form.readySlice ? t('workForm.needTitleAndPlan') : t('workForm.needTitle')
    return
  }
  if (form.readySlice && form.body.trim() === '') {
    problem.value = t('workForm.needTitleAndPlan')
    return
  }
  if (form.readySlice && !validSlug(branchSlug.value)) {
    problem.value = t('workForm.needBranch', { min: minSlug, max: maxSlug })
    return
  }
  const body: NewWorkItem = {
    repository_id: form.repository_id,
    title: form.title.trim(),
    body: form.body,
    priority: form.priority,
    ready_slice: form.readySlice,
    // An idea gets the type and the branch from its plan.
    commit_type: form.readySlice ? form.commitType : '',
    branch: form.readySlice ? branchSlug.value : '',
    // An idea names no paths: the plan does.
    planned_paths: form.readySlice ? splitLines(form.planned) : [],
    generated_paths: form.readySlice ? splitLines(form.generated) : [],
    // Only an idea has a plan step that reads references.
    plan_references: form.readySlice ? [] : form.planRefs.map((repository) => ({ repository, why: '' })),
    limits: {
      max_changed_lines: limitValue('max_changed_lines'),
      max_context_tokens: limitValue('max_context_tokens'),
      max_rework_rounds: limitValue('max_rework_rounds'),
      max_attempts: limitValue('max_attempts'),
      max_ci_reruns: limitValue('max_ci_reruns'),
      max_plan_rounds: limitValue('max_plan_rounds'),
    },
  }
  busy.value = true
  try {
    const created = await api.addWorkItem(body)
    reset()
    emit('created', created)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack form" novalidate @submit.prevent="submit">
    <p class="muted small" data-test="required-note">{{ t('form.requiredNote') }}</p>
    <div class="form-grid">
      <div class="field">
        <label for="wi-repository">{{ t('workForm.repository') }}</label>
        <select id="wi-repository" v-model="form.repository_id" required :disabled="busy">
          <option value="" disabled>{{ t('workForm.chooseRepository') }}</option>
          <option v-for="repository in repositories" :key="repository.id" :value="repository.id">
            {{ repository.name }}{{ repository.paused ? ` (${t('state.paused').toLowerCase()})` : '' }}
          </option>
        </select>
      </div>
      <div class="field">
        <label for="wi-priority">{{ t('workForm.priority') }}</label>
        <select id="wi-priority" v-model.number="form.priority" :disabled="busy">
          <option :value="0">{{ t('priority.low') }}</option>
          <option :value="1">{{ t('priority.normal') }}</option>
          <option :value="2">{{ t('priority.high') }}</option>
        </select>
      </div>
    </div>

    <div class="field">
      <label for="wi-title">{{ t('workForm.title') }}</label>
      <input id="wi-title" v-model="form.title" type="text" required :disabled="busy" />
      <!-- A ready slice has no plan, so this title goes to GitHub as it is. -->
      <span v-if="form.readySlice" class="hint" data-test="title-github-hint">{{ t('workForm.titleGithubHint') }}</span>
    </div>

    <div class="field">
      <label class="check-label" for="wi-ready-slice">
        <input id="wi-ready-slice" v-model="form.readySlice" type="checkbox" :disabled="busy" />
        {{ t('workForm.readySlice') }}
      </label>
      <span class="hint">{{ t('workForm.readySliceHint') }}</span>
    </div>

    <div class="field">
      <label for="wi-body">{{ form.readySlice ? t('workForm.plan') : t('workForm.idea') }}</label>
      <textarea
        id="wi-body"
        v-model="form.body"
        class="code"
        rows="9"
        :required="form.readySlice"
        :disabled="busy"
      ></textarea>
      <span class="hint">{{ form.readySlice ? t('workForm.planHint') : t('workForm.ideaHint') }}</span>
      <DictateButton v-model="form.body" :disabled="busy" />
    </div>

    <div v-if="!form.readySlice && repositories.length > 1" class="field" data-test="plan-references-field">
      <label for="wi-plan-reference">{{ t('workForm.planReferences') }}</label>
      <div v-if="form.planRefs.length > 0" class="row">
        <span v-for="name in form.planRefs" :key="name" class="badge neutral row" data-test="plan-reference-chip">
          <code>{{ name }}</code>
          <button
            type="button"
            class="btn small"
            :aria-label="t('workForm.planReferenceRemove', { name })"
            :title="t('workForm.planReferenceRemove', { name })"
            :disabled="busy"
            @click="form.planRefs = form.planRefs.filter((chosen) => chosen !== name)"
          >
            x
          </button>
        </span>
      </div>
      <select
        v-if="form.planRefs.length < maxPlanRefs"
        id="wi-plan-reference"
        :disabled="busy || refCandidates.length === 0"
        data-test="plan-reference-select"
        @change="addPlanRef"
      >
        <option value="">{{ t('workForm.planReferenceChoose') }}</option>
        <option v-for="repository in refCandidates" :key="repository.id" :value="repository.name">{{ repository.name }}</option>
      </select>
      <span class="hint">{{ t('workForm.planReferencesHint') }}</span>
    </div>

    <div v-if="form.readySlice" class="form-grid">
      <div class="field">
        <label for="wi-commit-type">{{ t('workForm.commitType') }}</label>
        <select id="wi-commit-type" v-model="form.commitType" :disabled="busy">
          <option v-for="type in commitTypes" :key="type" :value="type">{{ type }}</option>
        </select>
        <span class="hint">{{ t('workForm.commitTypeHint') }}</span>
      </div>
      <div class="field">
        <label for="wi-branch">{{ t('workForm.branch') }}</label>
        <input
          id="wi-branch"
          type="text"
          class="mono"
          autocomplete="off"
          spellcheck="false"
          :value="branchEdited ? form.branch : derivedBranch"
          :disabled="busy"
          @input="editBranch"
        />
        <span class="hint" data-test="branch-preview">
          {{ branchPreview !== '' ? t('workForm.branchPreview', { name: branchPreview }) : t('workForm.branchHint', { min: minSlug, max: maxSlug }) }}
        </span>
      </div>
    </div>

    <div v-if="form.readySlice" class="form-grid">
      <div class="field">
        <label for="wi-planned">{{ t('workForm.plannedPaths') }}</label>
        <textarea id="wi-planned" v-model="form.planned" class="code" rows="3" :disabled="busy"></textarea>
        <span class="hint">{{ t('workForm.plannedPathsHint') }}</span>
      </div>
      <div class="field">
        <label for="wi-generated">{{ t('workForm.generatedPaths') }}</label>
        <textarea id="wi-generated" v-model="form.generated" class="code" rows="3" :disabled="busy"></textarea>
        <span class="hint">{{ t('workForm.generatedPathsHint') }}</span>
      </div>
    </div>

    <details>
      <summary>{{ t('workForm.advanced') }}</summary>
      <div class="form-grid">
        <div v-for="field in limitFields" :key="field.key" class="field">
          <label :for="`wi-${field.key}`">{{ t(field.label) }}</label>
          <input
            :id="`wi-${field.key}`"
            v-model="form.limits[field.key]"
            type="number"
            min="0"
            step="1"
            inputmode="numeric"
            :placeholder="t('workForm.default')"
            :disabled="busy"
          />
          <span class="hint">{{ t(field.hint) }}</span>
        </div>
      </div>
    </details>

    <p v-if="problem !== ''" class="form-error" role="alert">{{ problem }}</p>

    <div class="row form-actions">
      <button type="submit" class="btn primary" :disabled="busy">{{ t('work.add') }}</button>
      <button type="button" class="btn" :disabled="busy" @click="emit('cancel')">
        {{ t('action.cancel') }}
      </button>
    </div>
  </form>
</template>
