<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { ADRChoice, LearningDecision, LearningState, WorkItemDetail } from '../api/types'
import { t, type MessageKey } from '../i18n'
import {
  adrDraftInvalid,
  adrDrafts as draftsOf,
  globalRecordChoiceOf,
  skillChoiceOf,
  skillDraftInvalid,
  skillDrafts as skillTextsOf,
  type Choice,
} from '../lib/proposals'
import { reportError } from '../state'
import AdrProposalCard from './AdrProposalCard.vue'
import SkillProposalCard from './SkillProposalCard.vue'

// The learnings step of a finished work item: its state, and while proposals are open the same
// choices as at the plan gate, accept, edit or reject each one.
const props = defineProps<{ item: WorkItemDetail }>()
const emit = defineEmits<{ changed: [] }>()

const learning = computed(() => props.item.learning ?? null)
const adrs = computed(() => learning.value?.adrs ?? [])
const adrStates = computed(() => learning.value?.adr_states ?? [])
const skills = computed(() => learning.value?.global_skills ?? [])
const skillStates = computed(() => learning.value?.skill_states ?? [])
const open = computed(() => learning.value?.state === 'proposed')
const hasProposals = computed(() => adrs.value.length + skills.value.length > 0)

const stateKeys: Record<LearningState, MessageKey> = {
  skipped: 'learnings.state.skipped',
  pending: 'learnings.state.pending',
  running: 'learnings.state.running',
  nothing: 'learnings.state.nothing',
  proposed: 'learnings.state.proposed',
  done: 'learnings.state.done',
  failed: 'learnings.state.failed',
}
const skipKeys: Record<string, MessageKey> = {
  switch_off: 'learnings.skip.switch_off',
  no_config_repo: 'learnings.skip.no_config_repo',
  config_repo: 'learnings.skip.config_repo',
  no_pull_request: 'learnings.skip.no_pull_request',
}
const tones: Record<LearningState, string> = {
  skipped: 'neutral',
  pending: 'neutral',
  running: 'active',
  nothing: 'neutral',
  proposed: 'warn',
  done: 'good',
  failed: 'bad',
}

const stateText = computed(() => (learning.value ? t(stateKeys[learning.value.state]) : ''))
const skipText = computed(() => {
  const key = learning.value ? skipKeys[learning.value.reason] : undefined
  return key ? t(key) : ''
})

const busy = ref(false)
const adrPicks = ref<Choice[]>([])
const adrDrafts = ref(draftsOf([]))
const skillPicks = ref<Choice[]>([])
const skillDrafts = ref<string[]>([])

// The choices start empty whenever the proposals change, so an old choice never meets a new text.
watch(
  // A string, not a list: a list is new on every poll and would wipe the choices of the owner.
  // The same proposals again give the same string. A changed text gives another one.
  () => `${learning.value?.state}:${JSON.stringify([adrs.value, skills.value])}`,
  () => {
    adrPicks.value = adrs.value.map(() => '')
    adrDrafts.value = draftsOf(adrs.value)
    skillPicks.value = skills.value.map(() => '')
    skillDrafts.value = skillTextsOf(skills.value)
  },
  { immediate: true },
)

const needsDecision = computed(
  () => open.value && (adrPicks.value.some((entry) => entry === '') || skillPicks.value.some((entry) => entry === '')),
)
const problem = computed(
  () =>
    adrPicks.value.some((entry, index) => adrDraftInvalid(entry, adrDrafts.value[index])) ||
    skillPicks.value.some((entry, index) => skillDraftInvalid(entry, skillDrafts.value[index])),
)
const canDecide = computed(() => open.value && !busy.value && !needsDecision.value && !problem.value)

async function decide(): Promise<void> {
  if (!canDecide.value) return
  const adrChoices: ADRChoice[] = adrs.value.map((_, index) =>
    globalRecordChoiceOf(adrPicks.value[index] ?? '', adrDrafts.value[index] ?? { title: '', context: '', decision: '', consequences: '' }),
  )
  const body: LearningDecision = {
    adrs: adrChoices,
    skills: skills.value.map((original, index) =>
      skillChoiceOf(skillPicks.value[index] ?? '', original, skillDrafts.value[index] ?? ''),
    ),
  }
  busy.value = true
  try {
    await api.decideLearning(props.item.id, body)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
    emit('changed')
  }
}
</script>

<template>
  <section v-if="learning" class="card stack" aria-labelledby="learnings-heading" data-test="learnings">
    <header class="row spread">
      <h2 id="learnings-heading">{{ t('learnings.heading') }}</h2>
      <span class="badge" :class="tones[learning.state]" data-test="learnings-state">{{ stateText }}</span>
    </header>
    <p class="muted small">{{ t('learnings.hint') }}</p>
    <p v-if="learning.state === 'skipped' && skipText" class="muted" data-test="learnings-skip">{{ skipText }}</p>
    <p v-if="learning.state === 'failed'" class="muted" data-test="learnings-failed">{{ t('learnings.failedHint') }}</p>
    <p v-if="learning.state === 'failed' && learning.reason" class="small prewrap">{{ learning.reason }}</p>
    <p v-if="learning.summary && learning.state !== 'failed'" class="prewrap" data-test="learnings-summary">{{ learning.summary }}</p>

    <template v-if="hasProposals">
      <p v-if="open" class="muted small" data-test="learnings-global-hint">{{ t('plan.global.hint') }}</p>
      <p v-if="needsDecision" class="muted small">{{ t('learnings.needDecision') }}</p>
      <div v-if="adrs.length > 0" class="stack concept" data-test="learnings-adrs">
        <h3>{{ t('plan.global.recordsHeading') }}</h3>
        <AdrProposalCard
          v-for="(proposal, index) in adrs"
          :key="`adr-${index}`"
          v-model:pick="adrPicks[index]"
          v-model:draft="adrDrafts[index]"
          :proposal="proposal"
          :state="adrStates[index]?.state"
          :open="open"
          :busy="busy"
          global
          :id-prefix="`learning-adr-${index}`"
        />
      </div>
      <div v-if="skills.length > 0" class="stack concept" data-test="learnings-skills">
        <h3>{{ t('plan.skill.heading') }}</h3>
        <SkillProposalCard
          v-for="(proposal, index) in skills"
          :key="`skill-${index}`"
          v-model:pick="skillPicks[index]"
          v-model:text="skillDrafts[index]"
          :proposal="proposal"
          :state="skillStates[index]?.state"
          :open="open"
          :busy="busy"
          :id-prefix="`learning-skill-${index}`"
        />
      </div>
      <div v-if="open" class="row actions">
        <button type="button" class="btn primary" data-test="learnings-decide" :disabled="!canDecide" @click="decide">
          {{ t('learnings.decide') }}
        </button>
      </div>
    </template>
  </section>
</template>
