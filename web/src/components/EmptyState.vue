<script setup lang="ts">
import AppIcon, { type IconName } from './AppIcon.vue'

defineProps<{ icon: IconName; title: string; hint?: string }>()
</script>

<template>
  <div class="empty-state card">
    <span class="empty-icon"><AppIcon :name="icon" :size="22" /></span>
    <p class="empty-title">{{ title }}</p>
    <p v-if="hint" class="muted small">{{ hint }}</p>
    <div v-if="$slots.default" class="empty-action">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.empty-state {
  display: grid;
  justify-items: center;
  gap: 6px;
  padding: 36px 16px;
  text-align: center;
}

.empty-icon {
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  border-radius: 50%;
  background: var(--surface-2);
  color: var(--muted);
  margin-bottom: 4px;
}

.empty-title {
  font-weight: 650;
}

.empty-action {
  margin-top: 8px;
}
</style>
