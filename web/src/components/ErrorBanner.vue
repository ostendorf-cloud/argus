<script setup lang="ts">
import { t, tn } from '../i18n'
import { dismissError, errors } from '../state'
</script>

<template>
  <div v-if="errors.length > 0" class="error-banner" role="alert">
    <div v-for="notice in errors" :key="notice.id" class="error-line">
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
