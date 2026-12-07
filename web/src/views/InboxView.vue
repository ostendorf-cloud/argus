<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Card } from '../api/types'
import InboxCard from '../components/InboxCard.vue'
import { usePolling } from '../lib/poll'
import { openCardCount, reportError } from '../state'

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
  <div class="page">
    <div class="page-head">
      <h1>Inbox</h1>
      <label class="row small">
        <input v-model="showAnswered" type="checkbox" />
        Show answered cards
      </label>
    </div>

    <p v-if="cards === null" class="card empty" role="status">Loading the inbox.</p>

    <template v-else>
      <p v-if="openCards.length === 0" class="card empty" data-test="empty">
        The inbox is empty. Nothing waits for you.
      </p>
      <InboxCard
        v-for="card in openCards"
        :key="card.id"
        :card="card"
        @answered="onAnswered"
      />

      <template v-if="showAnswered">
        <h2>Answered and withdrawn</h2>
        <p v-if="closedCards.length === 0" class="card empty">No answered cards yet.</p>
        <InboxCard v-for="card in closedCards" :key="card.id" :card="card" />
      </template>
    </template>
  </div>
</template>
