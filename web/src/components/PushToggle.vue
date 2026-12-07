<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { disablePush, enablePush, pushState, type PushState } from '../lib/push'
import { reportError } from '../state'

const state = ref<PushState | 'loading'>('loading')
const busy = ref(false)

const text = computed(() => {
  switch (state.value) {
    case 'loading':
      return 'Checking notifications.'
    case 'unsupported':
      return 'This browser does not support push notifications. On iOS, install the app to the home screen first.'
    case 'blocked':
      return 'Notifications are blocked for this site. Allow them in the browser settings.'
    case 'on':
      return 'Notifications are on for this browser.'
    default:
      return 'Notifications are off for this browser.'
  }
})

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
      {{ state === 'on' ? 'Disable notifications' : 'Enable notifications' }}
    </button>
  </div>
</template>

<style scoped>
.push {
  gap: 8px;
}

.push .btn {
  justify-self: start;
}
</style>
