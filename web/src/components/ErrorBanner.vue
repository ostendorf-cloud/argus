<script setup lang="ts">
import { dismissError, errors } from '../state'
</script>

<template>
  <div v-if="errors.length > 0" class="error-banner" role="alert">
    <div v-for="notice in errors" :key="notice.id" class="error-line">
      <p class="prewrap">
        <strong>Error:</strong> {{ notice.message }}
        <span v-if="notice.count > 1" class="num">({{ notice.count }} times)</span>
      </p>
      <button type="button" class="btn small" @click="dismissError(notice.id)">Dismiss</button>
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
  padding: 8px 24px;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.error-line + .error-line {
  border-top: 1px solid var(--bad-dot);
}

.error-line .btn {
  flex: none;
}

@media (max-width: 899px) {
  .error-line {
    padding: 8px 16px;
  }
}
</style>
