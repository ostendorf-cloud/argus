<script setup lang="ts">
import { setTheme, theme, type ThemeChoice } from '../lib/theme'
import AppIcon, { type IconName } from './AppIcon.vue'

const options: { value: ThemeChoice; label: string; icon: IconName }[] = [
  { value: 'system', label: 'System', icon: 'devices' },
  { value: 'light', label: 'Light', icon: 'sun' },
  { value: 'dark', label: 'Dark', icon: 'moon' },
]

// Arrow keys move the choice, as in a group of radio buttons.
function onKey(event: KeyboardEvent, index: number): void {
  const step = event.key === 'ArrowRight' || event.key === 'ArrowDown' ? 1 : event.key === 'ArrowLeft' || event.key === 'ArrowUp' ? -1 : 0
  if (step === 0) return
  event.preventDefault()
  const next = options[(index + step + options.length) % options.length]
  if (!next) return
  setTheme(next.value)
  const group = (event.currentTarget as HTMLElement).parentElement
  group?.querySelector<HTMLElement>(`[data-theme-option="${next.value}"]`)?.focus()
}
</script>

<template>
  <div class="segmented fill" role="radiogroup" aria-label="Theme">
    <button
      v-for="(option, index) in options"
      :key="option.value"
      type="button"
      role="radio"
      :aria-checked="theme === option.value"
      :tabindex="theme === option.value ? 0 : -1"
      :data-theme-option="option.value"
      @click="setTheme(option.value)"
      @keydown="onKey($event, index)"
    >
      <AppIcon :name="option.icon" :size="16" />
      {{ option.label }}
    </button>
  </div>
</template>
