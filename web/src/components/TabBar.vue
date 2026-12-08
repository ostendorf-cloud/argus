<script setup lang="ts">
import { nextTick, ref } from 'vue'

// A row of tabs with roving focus. The parent owns the panels and the selected tab.
// Arrow keys, Home and End move the selection, as the tabs pattern asks.
const props = defineProps<{
  tabs: { id: string; label: string }[]
  modelValue: string
  label: string
  /** Prefix of the element ids. A tab is "<prefix>-tab-<id>", its panel "<prefix>-panel-<id>". */
  idPrefix: string
}>()
const emit = defineEmits<{ 'update:modelValue': [id: string] }>()

const buttons = ref<HTMLButtonElement[]>([])

function select(index: number): void {
  const target = props.tabs[(index + props.tabs.length) % props.tabs.length]
  if (!target) return
  emit('update:modelValue', target.id)
  void nextTick(() => buttons.value.find((button) => button.id === `${props.idPrefix}-tab-${target.id}`)?.focus())
}

function onKey(event: KeyboardEvent, index: number): void {
  switch (event.key) {
    case 'ArrowRight':
      select(index + 1)
      break
    case 'ArrowLeft':
      select(index - 1)
      break
    case 'Home':
      select(0)
      break
    case 'End':
      select(props.tabs.length - 1)
      break
    default:
      return
  }
  event.preventDefault()
}
</script>

<template>
  <div class="tabs" role="tablist" :aria-label="label">
    <button
      v-for="(tab, index) in tabs"
      :id="`${idPrefix}-tab-${tab.id}`"
      :key="tab.id"
      ref="buttons"
      type="button"
      role="tab"
      class="tab"
      :data-tab="tab.id"
      :aria-selected="tab.id === modelValue"
      :aria-controls="tab.id === modelValue ? `${idPrefix}-panel-${tab.id}` : undefined"
      :tabindex="tab.id === modelValue ? 0 : -1"
      @click="emit('update:modelValue', tab.id)"
      @keydown="onKey($event, index)"
    >
      {{ tab.label }}
    </button>
  </div>
</template>

<style scoped>
.tabs {
  display: flex;
  gap: var(--s1);
  border-bottom: 1px solid var(--border);
  overflow-x: auto;
  scrollbar-width: thin;
}

.tab {
  flex: none;
  min-height: var(--target);
  padding: var(--s2) var(--s4);
  border: 0;
  border-bottom: 3px solid transparent;
  background: transparent;
  color: var(--muted);
  font-weight: 600;
  cursor: pointer;
}

.tab:hover {
  color: var(--text);
}

.tab[aria-selected='true'] {
  color: var(--text);
  border-bottom-color: var(--accent);
}
</style>
