<script setup lang="ts">
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Card } from '../api/types'
import EmptyState from '../components/EmptyState.vue'
import InboxCard from '../components/InboxCard.vue'
import LoadFailed from '../components/LoadFailed.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn } from '../i18n'
import { sentKey, type AnswerKind } from '../lib/answer'
import { usePolling } from '../lib/poll'
import { intakeNewCount, openCardCount, reportError } from '../state'

const cards = ref<Card[] | null>(null)
const showAnswered = ref(false)
const failed = ref(false)
const notice = ref('')
const noticeLine = ref<HTMLParagraphElement | null>(null)

const isOpen = (card: Card): boolean => card.answered_at === null && card.withdrawn_at === null

const openCards = computed(() => (cards.value ?? []).filter(isOpen))
const closedCards = computed(() =>
  (cards.value ?? [])
    .filter((card) => !isOpen(card))
    .sort((a, b) =>
      (b.answered_at ?? b.withdrawn_at ?? '').localeCompare(a.answered_at ?? a.withdrawn_at ?? ''),
    ),
)

// A new installation has no device and no repository yet. An empty inbox then names the next
// step in the order of the docs: a device, a repository, then work. A failed read only keeps
// the default hint.
const hasDevice = ref(true)
const hasRepository = ref(true)
const nextStep = computed<'device' | 'repository' | 'work'>(() =>
  !hasDevice.value ? 'device' : !hasRepository.value ? 'repository' : 'work',
)

async function loadSetup(): Promise<void> {
  try {
    const [devices, repositories] = await Promise.all([api.devices(), api.repositories()])
    hasDevice.value = devices.some((device) => !device.revoked)
    hasRepository.value = repositories.length > 0
  } catch {
    // The inbox itself works without it.
  }
}

async function load(): Promise<void> {
  const state = showAnswered.value ? 'all' : 'open'
  try {
    const result = await api.cards(state)
    // The toggle may have changed while the request was on its way.
    if (state !== (showAnswered.value ? 'all' : 'open')) return
    cards.value = result
    failed.value = false
    openCardCount.value = result.filter(isOpen).length
    if (result.every((card) => !isOpen(card))) await loadSetup()
  } catch (cause) {
    failed.value = true
    reportError(cause)
  }
}

const refresh = usePolling(load)

function retry(): void {
  failed.value = false
  void load()
}
watch(showAnswered, () => void load())

function onAnswered(updated: Card, kind: AnswerKind): void {
  if (!cards.value) return
  // A card that vanishes tells nothing: say what happened, as the answer the owner chose
  // implies, and move the focus to the message.
  notice.value = t(updated.withdrawn_at !== null ? 'inbox.cancelled' : sentKey(kind), { title: updated.work_item_title })
  void nextTick(() => noticeLine.value?.focus())
  cards.value = showAnswered.value
    ? cards.value.map((card) => (card.id === updated.id ? updated : card))
    : cards.value.filter((card) => card.id !== updated.id)
  openCardCount.value = cards.value.filter(isOpen).length
  void refresh()
}
</script>

<template>
  <PageHeader :title="t('nav.inbox')" :description="t('inbox.description')" width="narrow">
    <template #actions>
      <label class="check-label">
        <input v-model="showAnswered" type="checkbox" />
        {{ t('inbox.showAnswered') }}
      </label>
    </template>
  </PageHeader>

  <div class="page narrow">
    <LoadFailed v-if="cards === null && failed" @retry="retry" />
    <SkeletonList v-else-if="cards === null" :rows="3" tall :label="t('inbox.loading')" />

    <template v-else>
      <p v-if="notice !== ''" ref="noticeLine" class="card" role="status" tabindex="-1" data-test="answer-notice">
        {{ notice }}
      </p>
      <div v-if="intakeNewCount" class="card row spread" data-test="intake-note">
        <p>{{ tn('count.intakeWaiting', intakeNewCount) }}</p>
        <RouterLink class="btn small" :to="lp('/intake')">{{ t('inbox.intakeAction') }}</RouterLink>
      </div>
      <EmptyState
        v-if="openCards.length === 0"
        icon="inbox"
        :title="t('inbox.emptyTitle')"
        :hint="nextStep === 'work' ? t('inbox.emptyHint') : t(`inbox.nextHint.${nextStep}`)"
        data-test="empty"
      >
        <RouterLink v-if="nextStep === 'device'" class="btn primary" :to="lp('/devices')" data-test="next-device">
          {{ t('device.add') }}
        </RouterLink>
        <RouterLink v-else-if="nextStep === 'repository'" class="btn primary" :to="lp('/repositories')" data-test="next-repository">
          {{ t('repo.add') }}
        </RouterLink>
        <RouterLink v-else class="btn" :to="lp('/work')">{{ t('inbox.emptyAction') }}</RouterLink>
      </EmptyState>
      <InboxCard v-for="card in openCards" :key="card.id" :card="card" @answered="onAnswered" />

      <template v-if="showAnswered">
        <h2 class="section-title">{{ t('inbox.closedHeading') }}</h2>
        <p v-if="closedCards.length === 0" class="muted">{{ t('inbox.closedEmpty') }}</p>
        <InboxCard v-for="card in closedCards" :key="card.id" :card="card" />
      </template>
    </template>
  </div>
</template>
