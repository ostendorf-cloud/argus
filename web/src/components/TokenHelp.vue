<script setup lang="ts">
// Which permissions the token needs. Short on purpose: the guide has the long version.
import { t } from '../i18n'
</script>

<template>
  <div class="stack token-help" data-test="token-help">
    <p>{{ t('token.helpIntro') }}</p>
    <ul>
      <li>{{ t('token.helpContents') }}</li>
      <li>{{ t('token.helpPulls') }}</li>
      <li>{{ t('token.helpChecks') }}</li>
    </ul>
    <p>{{ t('token.helpFine') }}</p>
    <p>{{ t('token.helpClassic') }}</p>
    <p class="muted small">{{ t('token.helpPrivacy') }}</p>
  </div>
</template>

<style scoped>
.token-help ul {
  padding-left: var(--s5);
  display: grid;
  gap: var(--s1);
}
</style>
