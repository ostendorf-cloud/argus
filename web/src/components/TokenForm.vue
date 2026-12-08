<script setup lang="ts">
// Stores a GitHub personal access token. The server asks GitHub about it first and keeps it
// only when GitHub accepts it. The setup flow and the profile page both use it.
import { ref } from 'vue'
import { api } from '../api/client'
import type { Profile } from '../api/types'
import { t } from '../i18n'
import { errorMessage } from '../state'

defineProps<{ submitLabel?: string }>()
const emit = defineEmits<{ saved: [profile: Profile] }>()

const token = ref('')
const problem = ref('')
const busy = ref(false)

async function submit(): Promise<void> {
  if (busy.value) return
  problem.value = ''
  const value = token.value.trim()
  if (value === '') {
    problem.value = t('token.empty')
    return
  }
  busy.value = true
  try {
    const profile = await api.putToken(value)
    // The field does not keep the token any longer than the request.
    token.value = ''
    emit('saved', profile)
  } catch (cause) {
    problem.value = errorMessage(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack" data-test="token-form" novalidate @submit.prevent="submit">
    <div class="field">
      <label for="token-input">{{ t('token.label') }}</label>
      <input
        id="token-input"
        v-model="token"
        type="password"
        autocomplete="off"
        autocapitalize="off"
        spellcheck="false"
        placeholder="github_pat_..."
        data-test="token-input"
      />
      <p class="hint">{{ t('token.hint') }}</p>
    </div>
    <p v-if="problem !== ''" class="form-error" role="alert" data-test="token-problem">{{ problem }}</p>
    <div>
      <button type="submit" class="btn primary" :disabled="busy" data-test="token-save">
        {{ busy ? t('token.checking') : (submitLabel ?? t('token.save')) }}
      </button>
    </div>
  </form>
</template>
