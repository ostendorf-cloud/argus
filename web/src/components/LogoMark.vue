<script setup lang="ts">
withDefaults(defineProps<{ size?: number }>(), { size: 24 })
</script>

<template>
  <svg class="logo" :width="size" :height="size" viewBox="0 0 512 512" aria-hidden="true" focusable="false">
    <path
      d="M64 256c48-80 112-120 192-120s144 40 192 120c-48 80-112 120-192 120S112 336 64 256z"
      fill="none"
      stroke="currentColor"
      stroke-width="36"
      stroke-linejoin="round"
    />
    <circle class="pupil" cx="256" cy="256" r="64" />
  </svg>
</template>

<style scoped>
.logo {
  flex: none;
}

.pupil {
  fill: var(--accent);
}
</style>
