<script setup lang="ts">
import { ref, watch } from 'vue'
import { api } from '../api/client'
import type { Repository, RepositoryPolicy } from '../api/types'
import { t } from '../i18n'
import { reportError } from '../state'

// The advanced settings of one repository. Every control sends its own PATCH, so each setting
// stands alone. The preset sends one PATCH with several values and is only a shortcut.
const props = defineProps<{ repository: Repository }>()
const emit = defineEmits<{ changed: [policy: RepositoryPolicy] }>()

const busy = ref(false)
const saved = ref(false)
const fork = ref(props.repository.policy.fork)
watch(
  () => props.repository.policy.fork,
  (value) => {
    fork.value = value
  },
)

const id = (name: string): string => `adv-${props.repository.id}-${name}`

/** The values the preset "Foreign repository" sets. */
const FOREIGN: Partial<RepositoryPolicy> = {
  write_agent_files: false,
  change_instruction_files: false,
  write_skills: false,
  write_decisions: false,
  write_concept: false,
  use_repository_knowledge: true,
  argus_merges: false,
  pull_request_mode: 'none',
  branch_done: 'owner',
}

async function save(change: Partial<RepositoryPolicy>): Promise<boolean> {
  busy.value = true
  saved.value = false
  try {
    const updated = await api.patchRepository(props.repository.id, { policy: change })
    emit('changed', updated.policy)
    saved.value = true
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    busy.value = false
  }
}

type Flag =
  | 'write_agent_files'
  | 'change_instruction_files'
  | 'write_skills'
  | 'write_decisions'
  | 'write_concept'
  | 'use_repository_knowledge'
  | 'argus_merges'

async function setFlag(name: Flag, event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  if (!(await save({ [name]: wanted }))) input.checked = !wanted
}

async function setMode(event: Event): Promise<void> {
  const select = event.target as HTMLSelectElement
  const before = props.repository.policy.pull_request_mode
  if (!(await save({ pull_request_mode: select.value as RepositoryPolicy['pull_request_mode'] }))) select.value = before
}

async function setBranchDone(event: Event): Promise<void> {
  const select = event.target as HTMLSelectElement
  const before = props.repository.policy.branch_done
  if (!(await save({ branch_done: select.value as RepositoryPolicy['branch_done'] }))) select.value = before
}

async function saveFork(): Promise<void> {
  if (!(await save({ fork: fork.value.trim() }))) fork.value = props.repository.policy.fork
}
</script>

<template>
  <details class="advanced" data-test="advanced">
    <summary data-test="advanced-summary">{{ t('repo.advanced.summary') }}</summary>
    <div class="stack advanced-body">
      <p class="muted small">{{ t('repo.advanced.intro') }}</p>

      <div class="row">
        <button type="button" class="btn small" data-test="preset-foreign" :disabled="busy" @click="save(FOREIGN)">
          {{ t('repo.advanced.preset') }}
        </button>
        <span class="muted small">{{ t('repo.advanced.presetHelp') }}</span>
      </div>

      <div class="grid">
        <div class="field">
          <label class="check-label" :for="id('agent-files')">
            <input
              :id="id('agent-files')"
              type="checkbox"
              data-test="write-agent-files"
              :checked="repository.policy.write_agent_files"
              :disabled="busy"
              @change="setFlag('write_agent_files', $event)"
            />
            {{ t('repo.advanced.writeAgentFiles') }}
          </label>
          <span class="hint">{{ t('repo.advanced.writeAgentFilesHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('change-files')">
            <input
              :id="id('change-files')"
              type="checkbox"
              data-test="change-instruction-files"
              :checked="repository.policy.change_instruction_files"
              :disabled="busy"
              @change="setFlag('change_instruction_files', $event)"
            />
            {{ t('repo.advanced.changeInstructionFiles') }}
          </label>
          <span class="hint">{{ t('repo.advanced.changeInstructionFilesHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('skills')">
            <input
              :id="id('skills')"
              type="checkbox"
              data-test="write-skills"
              :checked="repository.policy.write_skills"
              :disabled="busy"
              @change="setFlag('write_skills', $event)"
            />
            {{ t('repo.advanced.writeSkills') }}
          </label>
          <span class="hint">{{ t('repo.advanced.writeSkillsHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('decisions')">
            <input
              :id="id('decisions')"
              type="checkbox"
              data-test="write-decisions"
              :checked="repository.policy.write_decisions"
              :disabled="busy"
              @change="setFlag('write_decisions', $event)"
            />
            {{ t('repo.advanced.writeDecisions') }}
          </label>
          <span class="hint">{{ t('repo.advanced.writeDecisionsHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('concept')">
            <input
              :id="id('concept')"
              type="checkbox"
              data-test="write-concept"
              :checked="repository.policy.write_concept"
              :disabled="busy"
              @change="setFlag('write_concept', $event)"
            />
            {{ t('repo.advanced.writeConcept') }}
          </label>
          <span class="hint">{{ t('repo.advanced.writeConceptHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('knowledge')">
            <input
              :id="id('knowledge')"
              type="checkbox"
              data-test="use-knowledge"
              :checked="repository.policy.use_repository_knowledge"
              :disabled="busy"
              @change="setFlag('use_repository_knowledge', $event)"
            />
            {{ t('repo.advanced.useKnowledge') }}
          </label>
          <span class="hint">{{ t('repo.advanced.useKnowledgeHelp') }}</span>
        </div>

        <div class="field">
          <label class="check-label" :for="id('merges')">
            <input
              :id="id('merges')"
              type="checkbox"
              data-test="argus-merges"
              :checked="repository.policy.argus_merges && repository.policy.pull_request_mode === 'ready'"
              :disabled="busy || repository.policy.pull_request_mode !== 'ready'"
              @change="setFlag('argus_merges', $event)"
            />
            {{ t('repo.advanced.merges') }}
          </label>
          <span class="hint">{{
            repository.policy.pull_request_mode === 'ready' ? t('repo.advanced.mergesHelp') : t('repo.advanced.mergesForced')
          }}</span>
        </div>

        <div class="field">
          <label :for="id('mode')">{{ t('repo.advanced.modeLabel') }}</label>
          <select
            :id="id('mode')"
            data-test="pull-request-mode"
            :value="repository.policy.pull_request_mode"
            :disabled="busy"
            @change="setMode"
          >
            <option value="ready">{{ t('repo.advanced.mode.ready') }}</option>
            <option value="draft">{{ t('repo.advanced.mode.draft') }}</option>
            <option value="none">{{ t('repo.advanced.mode.none') }}</option>
          </select>
          <span class="hint">{{ t('repo.advanced.modeHelp') }}</span>
        </div>

        <div v-if="repository.policy.pull_request_mode === 'none'" class="field">
          <label :for="id('done')">{{ t('repo.advanced.branchDoneLabel') }}</label>
          <select
            :id="id('done')"
            data-test="branch-done"
            :value="repository.policy.branch_done"
            :disabled="busy"
            @change="setBranchDone"
          >
            <option value="owner">{{ t('repo.advanced.branchDone.owner') }}</option>
            <option value="upstream">{{ t('repo.advanced.branchDone.upstream') }}</option>
          </select>
          <span class="hint">{{ t('repo.advanced.branchDoneHelp') }}</span>
        </div>

        <div class="field">
          <label :for="id('fork')">{{ t('repo.advanced.fork') }}</label>
          <div class="row">
            <input
              :id="id('fork')"
              v-model="fork"
              type="text"
              data-test="fork"
              placeholder="owner/name"
              autocapitalize="off"
              autocomplete="off"
              spellcheck="false"
              :disabled="busy"
              @keydown.enter.prevent="saveFork"
            />
            <button
              type="button"
              class="btn small"
              data-test="fork-save"
              :disabled="busy || fork.trim() === repository.policy.fork"
              @click="saveFork"
            >
              {{ t('repo.advanced.forkSave') }}
            </button>
          </div>
          <span class="hint">{{ t('repo.advanced.forkHelp') }}</span>
        </div>
      </div>
      <p v-if="saved" class="muted small" role="status" data-test="advanced-saved">{{ t('repo.advanced.saved') }}</p>
    </div>
  </details>
</template>

<style scoped>
.advanced-body {
  margin-top: var(--s3);
}

/* One column on a narrow screen, more columns where the width allows. */
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 18rem), 1fr));
  gap: var(--s4);
}

summary {
  cursor: pointer;
}
</style>
