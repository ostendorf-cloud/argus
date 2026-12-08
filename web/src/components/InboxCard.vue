<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '../api/client'
import type { Card } from '../api/types'
import { lp, t } from '../i18n'
import { formatDateTime, formatRelative } from '../lib/format'
import { isContinueReason, reasonLabel, reasonTone } from '../lib/status'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'

// An absent boolean prop is false in Vue, so the default has to be spelled out.
const props = withDefaults(defineProps<{ card: Card; linkWorkItem?: boolean }>(), {
  linkWorkItem: true,
})
const emit = defineEmits<{ answered: [card: Card] }>()

const text = ref('')
const busy = ref(false)

const open = computed(() => props.card.answered_at === null && props.card.withdrawn_at === null)
const fieldId = computed(() => `answer-${props.card.id}`)

// The quick answer is the word the server knows. It is data, so it is not translated.
const CONTINUE = 'Continue'

async function send(answer: string): Promise<void> {
  const trimmed = answer.trim()
  if (trimmed === '' || busy.value) return
  busy.value = true
  try {
    const updated = await api.answerCard(props.card.id, { answer: trimmed })
    text.value = ''
    emit('answered', updated)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <article class="card stack inbox-card" :aria-labelledby="`card-title-${card.id}`">
    <header class="row spread">
      <div class="head-text">
        <p class="muted small">{{ card.repository_name }}</p>
        <h2 :id="`card-title-${card.id}`">
          <RouterLink v-if="linkWorkItem" :to="lp(`/work/${card.work_item_id}`)">{{
            card.work_item_title
          }}</RouterLink>
          <template v-else>{{ card.work_item_title }}</template>
        </h2>
      </div>
      <div class="row">
        <span class="badge" :class="reasonTone(card.reason)">{{ reasonLabel(card.reason) }}</span>
        <span class="muted small" :title="formatDateTime(card.opened_at)">{{
          formatRelative(card.opened_at)
        }}</span>
      </div>
    </header>

    <p class="prewrap question">{{ card.question }}</p>

    <!-- A plan gate is decided on the page of the work item, with the plan in view. -->
    <div v-if="open && card.reason === 'plan_gate'" class="row">
      <RouterLink v-if="linkWorkItem" class="btn primary" :to="lp(`/work/${card.work_item_id}`)">
        {{ t('inbox.reviewPlan') }}
      </RouterLink>
      <p v-else class="muted small">{{ t('inbox.planGateHere') }}</p>
    </div>

    <form v-else-if="open" class="stack" @submit.prevent="send(text)">
      <div class="field">
        <label :for="fieldId">{{ t('inbox.yourAnswer') }}</label>
        <textarea :id="fieldId" v-model="text" rows="3" :disabled="busy"></textarea>
        <DictateButton v-model="text" :disabled="busy" quiet />
      </div>
      <div class="row">
        <button type="submit" class="btn primary" :disabled="busy || text.trim() === ''">
          {{ t('inbox.answer') }}
        </button>
        <button
          v-if="isContinueReason(card.reason)"
          type="button"
          class="btn"
          data-test="continue"
          :disabled="busy"
          @click="send(CONTINUE)"
        >
          {{ t('inbox.continue') }}
        </button>
      </div>
    </form>

    <div v-else class="stack closed">
      <template v-if="card.answered_at !== null">
        <p class="small muted">{{ t('inbox.answeredAt', { time: formatDateTime(card.answered_at) }) }}</p>
        <p class="prewrap answer">{{ card.answer }}</p>
      </template>
      <p v-else class="small muted">
        {{ t('inbox.withdrawnAt', { time: formatDateTime(card.withdrawn_at) }) }}
      </p>
    </div>
  </article>
</template>

<style scoped>
.head-text {
  min-width: 0;
  flex: 1 1 200px;
}

h2 {
  overflow-wrap: anywhere;
}

.question {
  padding: var(--s4);
  background: var(--surface-2);
  border-radius: var(--radius-sm);
}

.closed {
  gap: var(--s1);
}

.answer {
  padding-left: var(--s3);
  border-left: 3px solid var(--border-strong);
}
</style>
