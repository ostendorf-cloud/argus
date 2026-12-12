<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { api } from '../api/client'
import type { Card, CardOption } from '../api/types'
import { lp, t, type MessageKey } from '../i18n'
import { confirmation } from '../lib/confirm'
import { formatDateTime, formatRelative } from '../lib/format'
import { serverText } from '../lib/servertext'
import { isContinueReason, reasonLabel, reasonTone } from '../lib/status'
import { kindOf, type AnswerKind } from '../lib/answer'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'

// An absent boolean prop is false in Vue, so the default has to be spelled out.
const props = withDefaults(defineProps<{ card: Card; linkWorkItem?: boolean }>(), {
  linkWorkItem: true,
})
const emit = defineEmits<{ answered: [card: Card, kind: AnswerKind] }>()

const text = ref('')
const busy = ref(false)

const open = computed(() => props.card.answered_at === null && props.card.withdrawn_at === null)
const fieldId = computed(() => `answer-${props.card.id}`)

// The quick answer is the word the server knows. It is data, so it is not translated.
const CONTINUE = 'Continue'

const options = computed<CardOption[]>(() => props.card.options ?? [])
// The free text field of a card with options stays closed until the owner asks for it.
const other = ref(false)
const otherField = ref<HTMLTextAreaElement | null>(null)

const optionKeys: Record<string, MessageKey> = {
  continue: 'inbox.option.continue',
  cancel: 'inbox.option.cancel',
  recheck: 'inbox.option.recheck',
  done: 'inbox.option.done',
  rewrote: 'inbox.option.rewrote',
  drop: 'inbox.option.drop',
  replace: 'inbox.option.replace',
  resign: 'inbox.option.resign',
}

/** The options of the server are translated by their key. The options of a session are text. */
function optionText(option: CardOption): string {
  const key = option.key && Object.hasOwn(optionKeys, option.key) ? optionKeys[option.key] : undefined
  return key ? t(key) : option.label
}

const isRecommended = (index: number): boolean => props.card.recommend === index + 1

// A signature card whose key GitHub does not know and a profile owns offers the registration. The
// click is the confirmation. The key goes into the account, then the card is answered with the
// option "check again".
const registerKey = computed(() => (open.value ? (props.card.register_key ?? null) : null))
const recheckOption = computed(() => options.value.find((option) => option.key === 'recheck') ?? null)

async function registerAndRecheck(): Promise<void> {
  const key = registerKey.value
  const recheck = recheckOption.value
  if (busy.value || key === null || recheck === null) return
  busy.value = true
  try {
    await api.registerSigningKey({ key: key.key, profile_id: key.profile_id })
  } catch (cause) {
    reportError(cause)
    busy.value = false
    return
  }
  busy.value = false
  await send(recheck.label, 'recheck')
}

async function choose(option: CardOption): Promise<void> {
  if (busy.value) return
  if (option.key !== 'cancel') {
    await send(option.label, kindOf(option.key))
    return
  }
  const sure = await confirmation.ask({
    title: t('confirm.workCancel.title', { title: props.card.work_item_title }),
    message: t('confirm.workCancel.text'),
    confirmLabel: t('confirm.workCancel.action'),
    destructive: true,
  })
  if (!sure) return
  busy.value = true
  try {
    await api.cancelWorkItem(props.card.work_item_id)
    // The cancel withdraws the card.
    emit('answered', { ...props.card, withdrawn_at: new Date().toISOString() }, 'cancel')
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function openOther(): Promise<void> {
  other.value = true
  await nextTick()
  otherField.value?.focus()
}

async function send(answer: string, kind: AnswerKind = 'answer'): Promise<void> {
  const trimmed = answer.trim()
  if (trimmed === '' || busy.value) return
  busy.value = true
  try {
    const updated = await api.answerCard(props.card.id, { answer: trimmed })
    text.value = ''
    emit('answered', updated, kind)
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

    <p class="prewrap question">{{ serverText(card.msg, card.question) }}</p>

    <p v-if="open && card.compare_url" class="small" data-test="compare-link">
      <a :href="card.compare_url" target="_blank" rel="noopener noreferrer">{{ t('inbox.compareBranch') }}</a>
    </p>

    <!-- A plan gate is decided on the page of the work item, with the plan in view. -->
    <div v-if="open && card.reason === 'plan_gate'" class="row">
      <RouterLink v-if="linkWorkItem" class="btn primary" :to="lp(`/work/${card.work_item_id}`)">
        {{ t('inbox.reviewPlan') }}
      </RouterLink>
      <p v-else class="muted small">{{ t('inbox.planGateHere') }}</p>
    </div>

    <!-- The learnings are decided in the panel of the finished work item. The entry has no answer. -->
    <div v-else-if="open && card.reason === 'learning_proposals'" class="row">
      <RouterLink v-if="linkWorkItem" class="btn primary" :to="lp(`/work/${card.work_item_id}`)">
        {{ t('inbox.reviewLearnings') }}
      </RouterLink>
    </div>

    <div v-else-if="open && options.length > 0" class="stack">
      <ul class="choices" role="group" :aria-label="t('inbox.choices')">
        <li v-for="(option, index) in options" :key="option.label">
          <button
            type="button"
            class="btn choice"
            :class="{ primary: isRecommended(index) }"
            data-test="option"
            :disabled="busy"
            @click="choose(option)"
          >
            <span>{{ optionText(option) }}</span
            >{{ ' ' }}<span v-if="isRecommended(index)" class="badge good" data-test="recommended">{{
              t('inbox.recommended')
            }}</span>
          </button>
        </li>
        <li v-if="registerKey?.can_register && recheckOption">
          <button
            type="button"
            class="btn choice"
            data-test="register-key"
            :disabled="busy"
            @click="registerAndRecheck"
          >
            <span>{{ t('inbox.registerKey') }}</span>
            <span class="small muted block" data-test="register-key-detail">{{
              t('inbox.registerKeyFor', { fingerprint: registerKey.fingerprint, label: registerKey.profile_label })
            }}</span>
          </button>
        </li>
        <li>
          <button
            type="button"
            class="btn choice"
            data-test="other"
            :aria-expanded="other"
            :aria-controls="fieldId"
            :disabled="busy"
            @click="openOther"
          >
            {{ t('inbox.otherAnswer') }}
          </button>
        </li>
      </ul>
      <p v-if="registerKey && !registerKey.can_register" class="muted small" data-test="register-key-unavailable">
        {{ t('inbox.registerKeyUnavailable') }}
      </p>
      <form v-show="other" class="stack" @submit.prevent="send(text)">
        <div class="field">
          <label :for="fieldId">{{ t('inbox.yourAnswer') }}</label>
          <textarea :id="fieldId" ref="otherField" v-model="text" rows="3" :disabled="busy"></textarea>
          <DictateButton v-model="text" :disabled="busy" quiet />
        </div>
        <div class="row">
          <button type="submit" class="btn primary" :disabled="busy || text.trim() === ''">
            {{ t('inbox.answer') }}
          </button>
        </div>
      </form>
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
          @click="send(CONTINUE, 'continue')"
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

.choices {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.choice {
  display: inline-flex;
  align-items: center;
  gap: var(--s2);
  text-align: left;
  /* A long answer wraps inside its button instead of leaving the card. */
  white-space: normal;
  max-width: 100%;
}

.choices li {
  max-width: 100%;
}

.closed {
  gap: var(--s1);
}

.answer {
  padding-left: var(--s3);
  border-left: 3px solid var(--border-strong);
}
</style>
