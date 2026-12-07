<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { t, type MessageKey } from '../i18n'
import { disablePush, enablePush, pushState, type PushState } from '../lib/push'
import { reportError } from '../state'

const state = ref<PushState | 'loading'>('loading')
const busy = ref(false)

const textKeys: Record<PushState | 'loading', MessageKey> = {
  loading: 'push.checking',
  unsupported: 'push.unsupported',
  blocked: 'push.blocked',
  on: 'push.on',
  off: 'push.off',
}
const text = computed(() => t(textKeys[state.value]))

onMounted(async () => {
  try {
    state.value = await pushState()
  } catch (cause) {
    state.value = 'off'
    reportError(cause)
  }
})

async function toggle(): Promise<void> {
  busy.value = true
  try {
    state.value = state.value === 'on' ? await disablePush() : await enablePush()
  } catch (cause) {
    reportError(cause)
    state.value = await pushState().catch(() => 'off' as const)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="stack push">
    <p class="small" role="status">{{ text }}</p>
    <button
      v-if="state === 'on' || state === 'off'"
      type="button"
      class="btn"
      :disabled="busy"
      @click="toggle"
    >
      {{ state === 'on' ? t('push.disable') : t('push.enable') }}
    </button>
  </div>
</template>

<style scoped>
.push {
  gap: var(--s2);
}

/* The label is long in some languages. In a narrow panel it may take two lines. */
.push .btn {
  justify-self: start;
  max-width: 100%;
  white-space: normal;
  text-align: left;
}
</style>
