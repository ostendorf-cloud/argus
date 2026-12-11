<script setup lang="ts">
// Shown in place of the loading skeleton when the first load of a page failed. The error
// itself is in the banner. This block says what to do next.
import { t } from '../i18n'
import EmptyState from './EmptyState.vue'

defineEmits<{ retry: [] }>()
</script>

<template>
  <EmptyState icon="alert" :title="t('state.failedTitle')" :hint="t('state.failedHint')" data-test="load-failed" role="alert">
    <button type="button" class="btn primary" data-test="load-retry" @click="$emit('retry')">
      {{ t('action.retry') }}
    </button>
  </EmptyState>
</template>
