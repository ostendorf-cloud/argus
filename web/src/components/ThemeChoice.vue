<script setup lang="ts">
import { t, type MessageKey } from '../i18n'
import { setTheme, theme, type ThemeChoice } from '../lib/theme'
import AppIcon, { type IconName } from './AppIcon.vue'

const options: { value: ThemeChoice; label: MessageKey; icon: IconName }[] = [
  { value: 'system', label: 'theme.system', icon: 'devices' },
  { value: 'light', label: 'theme.light', icon: 'sun' },
  { value: 'dark', label: 'theme.dark', icon: 'moon' },
]

// Arrow keys move the choice, as in a group of radio buttons.
function onKey(event: KeyboardEvent, index: number): void {
  const forward = event.key === 'ArrowRight' || event.key === 'ArrowDown'
  const back = event.key === 'ArrowLeft' || event.key === 'ArrowUp'
  if (!forward && !back) return
  event.preventDefault()
  const next = options[(index + (forward ? 1 : -1) + options.length) % options.length]
  if (!next) return
  setTheme(next.value)
  const group = (event.currentTarget as HTMLElement).parentElement
  group?.querySelector<HTMLElement>(`[data-theme-option="${next.value}"]`)?.focus()
}
</script>

<template>
  <div class="segmented fill" role="radiogroup" :aria-label="t('theme.label')">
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
      {{ t(option.label) }}
    </button>
  </div>
</template>
