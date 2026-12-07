<script setup lang="ts">
import AppIcon, { type IconName } from './AppIcon.vue'

defineProps<{ icon: IconName; title: string; hint?: string }>()
</script>

<template>
  <div class="empty-state card">
    <span class="empty-icon"><AppIcon :name="icon" :size="24" /></span>
    <p class="empty-title">{{ title }}</p>
    <p v-if="hint" class="muted empty-hint">{{ hint }}</p>
    <div v-if="$slots.default" class="empty-action">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.empty-state {
  display: grid;
  justify-items: center;
  gap: var(--s2);
  padding: var(--s8) var(--s5);
  text-align: center;
}

.empty-icon {
  display: grid;
  place-items: center;
  width: 52px;
  height: 52px;
  border-radius: 50%;
  background: var(--surface-2);
  color: var(--muted);
  margin-bottom: var(--s2);
}

.empty-title {
  font-weight: 650;
  font-size: 1.05rem;
}

.empty-hint {
  max-width: 52ch;
}

.empty-action {
  margin-top: var(--s3);
}
</style>
