<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Card } from '../api/types'
import EmptyState from '../components/EmptyState.vue'
import InboxCard from '../components/InboxCard.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn } from '../i18n'
import { usePolling } from '../lib/poll'
import { intakeNewCount, openCardCount, reportError } from '../state'

const cards = ref<Card[] | null>(null)
const showAnswered = ref(false)

const isOpen = (card: Card): boolean => card.answered_at === null && card.withdrawn_at === null

const openCards = computed(() => (cards.value ?? []).filter(isOpen))
const closedCards = computed(() =>
  (cards.value ?? [])
    .filter((card) => !isOpen(card))
    .sort((a, b) =>
      (b.answered_at ?? b.withdrawn_at ?? '').localeCompare(a.answered_at ?? a.withdrawn_at ?? ''),
    ),
)

async function load(): Promise<void> {
  const state = showAnswered.value ? 'all' : 'open'
  try {
    const result = await api.cards(state)
    // The toggle may have changed while the request was on its way.
    if (state !== (showAnswered.value ? 'all' : 'open')) return
    cards.value = result
    openCardCount.value = result.filter(isOpen).length
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)
watch(showAnswered, () => void load())

function onAnswered(updated: Card): void {
  if (!cards.value) return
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
    <SkeletonList v-if="cards === null" :rows="3" tall :label="t('inbox.loading')" />

    <template v-else>
      <div v-if="intakeNewCount" class="card row spread" data-test="intake-note">
        <p>{{ tn('count.intakeWaiting', intakeNewCount) }}</p>
        <RouterLink class="btn small" :to="lp('/intake')">{{ t('inbox.intakeAction') }}</RouterLink>
      </div>
      <EmptyState
        v-if="openCards.length === 0"
        icon="inbox"
        :title="t('inbox.emptyTitle')"
        :hint="t('inbox.emptyHint')"
        data-test="empty"
      >
        <RouterLink class="btn" :to="lp('/work')">{{ t('inbox.emptyAction') }}</RouterLink>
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
