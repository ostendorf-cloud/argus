<script setup lang="ts">
// A quiet placeholder with the shape of a list, so the page does not jump when data arrives.
import { t } from '../i18n'

withDefaults(defineProps<{ rows?: number; label?: string; tall?: boolean }>(), {
  rows: 4,
  label: undefined,
  tall: false,
})
</script>

<template>
  <div class="skeleton card" :class="{ tall }" role="status">
    <span class="sr-only">{{ label ?? t('state.loading') }}</span>
    <div v-for="row in rows" :key="row" class="line" aria-hidden="true">
      <span class="bar long"></span>
      <span class="bar short"></span>
    </div>
  </div>
</template>

<style scoped>
.skeleton {
  padding: 0;
}

.line {
  display: grid;
  gap: var(--s2);
  padding: var(--s5) var(--s6);
}

.tall .line {
  padding: var(--s7) var(--s6);
}

.line + .line {
  border-top: 1px solid var(--border);
}

.bar {
  display: block;
  height: 10px;
  border-radius: 5px;
  background: var(--surface-3);
}

.bar.long {
  width: min(100%, 340px);
}

.bar.short {
  width: min(70%, 520px);
  background: var(--surface-2);
}

@media (prefers-reduced-motion: no-preference) {
  .bar {
    animation: pulse 1.4s ease-in-out infinite;
  }
}

@keyframes pulse {
  50% {
    opacity: 0.45;
  }
}
</style>
