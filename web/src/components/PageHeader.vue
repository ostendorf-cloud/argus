<script setup lang="ts">
// The bar at the top of every view: title, a short description and the primary action.
// In the drawer layout the top bar shows the title, so this one hides its own unless the
// title says more than the name of the view, as on a work item.
defineProps<{ title: string; description?: string; keepTitle?: boolean }>()
</script>

<template>
  <header
    class="page-header"
    :class="{ 'keep-title': keepTitle, bare: !keepTitle && !description && !$slots.actions }"
  >
    <div class="ph-text">
      <slot name="above" />
      <h1>{{ title }}</h1>
      <p v-if="description" class="ph-description">{{ description }}</p>
    </div>
    <div v-if="$slots.actions" class="ph-actions">
      <slot name="actions" />
    </div>
  </header>
</template>
