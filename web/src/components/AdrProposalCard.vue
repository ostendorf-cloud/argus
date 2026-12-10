<script setup lang="ts">
import type { ADRProposal } from '../api/types'
import { t } from '../i18n'
import { MAX_ADR_TITLE, proposalStateText } from '../lib/adr'
import type { Choice } from '../lib/proposals'
import MarkdownText from './MarkdownText.vue'

// One proposed decision record: its text, and while the decision is open the choice to accept,
// edit or reject it. The plan gate and the learnings of a finished work item both show it.
const props = defineProps<{
  proposal: ADRProposal
  /** The state after the owner decided. Empty or proposed while the decision is open. */
  state?: string
  /** True while the owner can still decide. */
  open: boolean
  busy: boolean
  /** True for a record that goes to the configuration repository. It gets a badge. */
  global?: boolean
  /** The id prefix of the edit fields, unique on the page. */
  idPrefix: string
}>()

// A list index may be out of range for the parent, so both models take undefined. It reads as
// no choice and no draft.
const pick = defineModel<Choice | undefined>('pick', { required: true })
const draft = defineModel<ADRProposal | undefined>('draft', { required: true })

function choose(next: Choice): void {
  pick.value = next
  if (next === 'edit' && draft.value === undefined) draft.value = { ...props.proposal }
}
</script>

<template>
  <article class="slice stack tight" data-test="plan-adr">
    <header class="row spread">
      <h4>
        {{ proposal.title }}
        <span v-if="global" class="badge active" data-test="global-badge">{{ t('plan.global.badge') }}</span>
      </h4>
      <span v-if="state && state !== 'proposed'" class="badge" :class="state === 'accepted' ? 'good' : 'neutral'">
        {{ proposalStateText(state) }}
      </span>
    </header>
    <template v-if="pick !== 'edit' || !open">
      <div v-if="proposal.context" class="stack tight">
        <h5>{{ t('adr.context') }}</h5>
        <MarkdownText :source="proposal.context" />
      </div>
      <div class="stack tight">
        <h5>{{ t('adr.decision') }}</h5>
        <MarkdownText :source="proposal.decision" />
      </div>
      <div v-if="proposal.consequences" class="stack tight">
        <h5>{{ t('adr.consequences') }}</h5>
        <MarkdownText :source="proposal.consequences" />
      </div>
    </template>

    <template v-if="open">
      <div class="segmented" role="group" :aria-label="t('plan.adr.decisionFor', { title: proposal.title })">
        <button type="button" data-test="adr-accept" :aria-pressed="pick === 'accept'" :disabled="busy" @click="choose('accept')">
          {{ t('plan.adr.accept') }}
        </button>
        <button type="button" data-test="adr-edit" :aria-pressed="pick === 'edit'" :disabled="busy" @click="choose('edit')">
          {{ t('plan.adr.edit') }}
        </button>
        <button type="button" data-test="adr-reject" :aria-pressed="pick === 'reject'" :disabled="busy" @click="choose('reject')">
          {{ t('plan.adr.reject') }}
        </button>
      </div>
      <slot name="options" :pick="pick"></slot>
      <div v-if="pick === 'edit' && draft" class="stack">
        <div class="field">
          <label :for="`${idPrefix}-title`">{{ t('adr.title') }}</label>
          <input :id="`${idPrefix}-title`" v-model="draft.title" type="text" :maxlength="MAX_ADR_TITLE" :disabled="busy" />
        </div>
        <div class="field">
          <label :for="`${idPrefix}-context`">{{ t('adr.context') }}</label>
          <textarea :id="`${idPrefix}-context`" v-model="draft.context" rows="3" :disabled="busy"></textarea>
        </div>
        <div class="field">
          <label :for="`${idPrefix}-decision`">{{ t('adr.decision') }}</label>
          <textarea :id="`${idPrefix}-decision`" v-model="draft.decision" rows="3" :disabled="busy"></textarea>
        </div>
        <div class="field">
          <label :for="`${idPrefix}-consequences`">{{ t('adr.consequences') }}</label>
          <textarea :id="`${idPrefix}-consequences`" v-model="draft.consequences" rows="3" :disabled="busy"></textarea>
        </div>
      </div>
    </template>
  </article>
</template>
