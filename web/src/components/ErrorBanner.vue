<script setup lang="ts">
import { t, tn } from '../i18n'
import { computed } from 'vue'
import { dismissError, errors } from '../state'

const props = defineProps<{
  /** Shows only the errors reported at or after this mark of the order of reports. */
  since?: number
}>()

const shown = computed(() => (props.since === undefined ? errors : errors.filter((notice) => notice.seq >= props.since!)))
</script>

<template>
  <div v-if="shown.length > 0" class="error-banner" role="alert">
    <div v-for="notice in shown" :key="notice.id" class="error-line">
      <!-- The message is server text and stays as it came. -->
      <p class="prewrap">
        <strong>{{ t('error.prefix') }}</strong> {{ notice.message }}
        <span v-if="notice.count > 1" class="num">({{ tn('count.errorTimes', notice.count) }})</span>
      </p>
      <button type="button" class="btn small" @click="dismissError(notice.id)">
        {{ t('action.dismiss') }}
      </button>
    </div>
  </div>
</template>

<style scoped>
.error-banner {
  flex: none;
  max-height: 40dvh;
  overflow-y: auto;
  background: var(--bad-bg);
  color: var(--bad-text);
  border-bottom: 1px solid var(--bad-dot);
}

.error-line {
  padding: var(--s2) var(--page-x);
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
}

.error-line + .error-line {
  border-top: 1px solid var(--bad-dot);
}

.error-line .btn {
  flex: none;
}
</style>
