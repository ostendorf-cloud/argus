<script setup lang="ts">
import type { SkillProposal } from '../api/types'
import { t } from '../i18n'
import { proposalStateText } from '../lib/adr'
import type { Choice } from '../lib/proposals'

// One proposed global skill: its description and text, and while the decision is open the
// choice to accept, edit or reject it. Only the text can be edited. The plan gate and the
// learnings of a finished work item both show it.
defineProps<{
  proposal: SkillProposal
  /** The state after the owner decided. Empty or proposed while the decision is open. */
  state?: string
  /** True while the owner can still decide. */
  open: boolean
  busy: boolean
  /** The id prefix of the edit field, unique on the page. */
  idPrefix: string
}>()

// A list index may be out of range for the parent, so both models take undefined. It reads as
// no choice and no text.
const pick = defineModel<Choice | undefined>('pick', { required: true })
const text = defineModel<string | undefined>('text', { required: true })
</script>

<template>
  <article class="slice stack tight" data-test="plan-skill">
    <header class="row spread">
      <h4>
        {{ proposal.name }}
        <span class="badge active">{{ t('plan.global.badge') }}</span>
      </h4>
      <span v-if="state && state !== 'proposed'" class="badge" :class="state === 'accepted' ? 'good' : 'neutral'">
        {{ proposalStateText(state) }}
      </span>
    </header>
    <p>{{ proposal.description }}</p>
    <pre v-if="pick !== 'edit' || !open" class="codeblock" data-test="skill-text">{{ proposal.text }}</pre>
    <template v-if="open">
      <div class="segmented" role="group" :aria-label="t('plan.skill.decisionFor', { name: proposal.name })">
        <button type="button" data-test="skill-accept" :aria-pressed="pick === 'accept'" :disabled="busy" @click="pick = 'accept'">
          {{ t('plan.adr.accept') }}
        </button>
        <button type="button" data-test="skill-edit" :aria-pressed="pick === 'edit'" :disabled="busy" @click="pick = 'edit'">
          {{ t('plan.adr.edit') }}
        </button>
        <button type="button" data-test="skill-reject" :aria-pressed="pick === 'reject'" :disabled="busy" @click="pick = 'reject'">
          {{ t('plan.adr.reject') }}
        </button>
      </div>
      <div v-if="pick === 'edit'" class="field">
        <label :for="`${idPrefix}-text`">{{ t('plan.skill.textLabel') }}</label>
        <textarea :id="`${idPrefix}-text`" v-model="text" class="code" rows="14" :disabled="busy"></textarea>
      </div>
    </template>
  </article>
</template>
