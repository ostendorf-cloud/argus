<script setup lang="ts">
// The author name and email of the commits Argus makes for you. The setup flow and the
// profile page both use it.
import { ref, watch } from 'vue'
import { api } from '../api/client'
import type { Profile } from '../api/types'
import { t } from '../i18n'
import { errorMessage } from '../state'

const props = defineProps<{ profile: Profile | null; submitLabel?: string }>()
const emit = defineEmits<{ saved: [profile: Profile] }>()

const name = ref(props.profile?.git_name ?? '')
const email = ref(props.profile?.git_email ?? '')
const problem = ref('')
const busy = ref(false)

// The profile arrives after the form is on the screen. A change of the user's own input is
// not overwritten: only an empty form takes the stored values.
watch(
  () => props.profile,
  (profile) => {
    if (profile && name.value === '' && email.value === '') {
      name.value = profile.git_name
      email.value = profile.git_email
    }
  },
)

async function submit(): Promise<void> {
  if (busy.value) return
  problem.value = ''
  const trimmedName = name.value.trim()
  const trimmedEmail = email.value.trim()
  if (trimmedName === '' || !trimmedEmail.includes('@')) {
    problem.value = t('identity.invalid')
    return
  }
  busy.value = true
  try {
    emit('saved', await api.putProfile({ git_name: trimmedName, git_email: trimmedEmail }))
  } catch (cause) {
    problem.value = errorMessage(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack" data-test="identity-form" novalidate @submit.prevent="submit">
    <div class="field">
      <label for="identity-name">{{ t('identity.name') }}</label>
      <input id="identity-name" v-model="name" type="text" autocomplete="name" data-test="identity-name-input" />
    </div>
    <div class="field">
      <label for="identity-email">{{ t('identity.email') }}</label>
      <input
        id="identity-email"
        v-model="email"
        type="text"
        inputmode="email"
        autocomplete="email"
        data-test="identity-email-input"
      />
      <p class="hint">{{ t('identity.emailHint') }}</p>
    </div>
    <p v-if="problem !== ''" class="form-error" role="alert" data-test="identity-problem">{{ problem }}</p>
    <div>
      <button type="submit" class="btn primary" :disabled="busy" data-test="identity-save">
        {{ submitLabel ?? t('action.save') }}
      </button>
    </div>
  </form>
</template>
