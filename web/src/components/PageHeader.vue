<script setup lang="ts">
// The bar at the top of every view: title, a short description and the primary action.
// Its content sits in the same centred column as the body below, so both line up.
// In the drawer layout the top bar shows the title, so this one hides its own unless the
// title says more than the name of the view, as on a work item.
withDefaults(
  defineProps<{
    title: string
    description?: string
    keepTitle?: boolean
    /** The width of the column. It has to match the page below. */
    width?: 'narrow' | 'normal' | 'wide'
  }>(),
  { description: undefined, width: 'normal' },
)
</script>

<template>
  <header
    class="page-header"
    :class="{ 'keep-title': keepTitle, bare: !keepTitle && !description && !$slots.actions }"
  >
    <div class="ph-inner" :class="width">
      <div class="ph-text">
        <slot name="above" />
        <h1>{{ title }}</h1>
        <p v-if="description" class="ph-description">{{ description }}</p>
      </div>
      <div v-if="$slots.actions" class="ph-actions">
        <slot name="actions" />
      </div>
    </div>
  </header>
</template>
