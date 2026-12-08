<script setup lang="ts">
// The commit identity of a user who signed in with GitHub. The name is the one of the account
// and cannot be typed. The email is one of the verified addresses of the account. The setup flow
// and the profile page both use it.
import { onMounted, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Profile, ProfileEmail } from '../api/types'
import { t } from '../i18n'
import { errorMessage } from '../state'

const props = defineProps<{ profile: Profile | null; submitLabel?: string }>()
const emit = defineEmits<{ saved: [profile: Profile] }>()

const emails = ref<ProfileEmail[]>([])
const loaded = ref(false)
// Nothing is chosen until the list of the account is here.
const chosen = ref('')
const problem = ref('')
const busy = ref(false)

// The stored address is the choice, unless the list no longer has it.
function pick(): void {
  const stored = props.profile?.git_email ?? ''
  const known = emails.value.some((entry) => entry.email.toLowerCase() === stored.toLowerCase())
  chosen.value = known ? (emails.value.find((entry) => entry.email.toLowerCase() === stored.toLowerCase())?.email ?? stored) : (emails.value[0]?.email ?? '')
}

onMounted(async () => {
  try {
    emails.value = (await api.profileEmails()).emails
    pick()
  } catch (cause) {
    problem.value = errorMessage(cause)
  } finally {
    loaded.value = true
  }
})

watch(() => props.profile?.git_email, () => {
  if (loaded.value) pick()
})

function describe(entry: ProfileEmail): string {
  if (entry.noreply) return t('identity.noreply', { email: entry.email })
  if (entry.primary) return t('identity.primary', { email: entry.email })
  return entry.email
}

async function submit(): Promise<void> {
  if (busy.value || chosen.value === '') return
  problem.value = ''
  busy.value = true
  try {
    // The name stays the one of the account: it is not sent.
    emit('saved', await api.putProfile({ git_name: '', git_email: chosen.value }))
  } catch (cause) {
    problem.value = errorMessage(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack" data-test="github-identity-form" novalidate @submit.prevent="submit">
    <dl class="facts">
      <div>
        <dt>{{ t('identity.githubName') }}</dt>
        <dd data-test="github-identity-name">{{ profile?.git_name ?? '' }}</dd>
      </div>
    </dl>
    <p v-if="!loaded" class="muted" role="status">{{ t('state.loading') }}</p>
    <fieldset v-else-if="emails.length > 0" class="field emails">
      <legend>{{ t('identity.pickEmail') }}</legend>
      <label v-for="entry in emails" :key="entry.email" class="choice">
        <input v-model="chosen" type="radio" name="github-email" :value="entry.email" data-test="github-email-option" />
        <span>{{ describe(entry) }}</span>
      </label>
      <p class="hint">{{ t('identity.pickEmailHint') }}</p>
    </fieldset>
    <p v-if="problem !== ''" class="form-error" role="alert" data-test="identity-problem">{{ problem }}</p>
    <div>
      <button type="submit" class="btn primary" :disabled="busy || !loaded || chosen === ''" data-test="identity-save">
        {{ submitLabel ?? t('action.save') }}
      </button>
    </div>
  </form>
</template>

<style scoped>
.emails {
  border: 0;
  padding: 0;
  margin: 0;
  display: grid;
  gap: var(--s2);
}

.choice {
  display: flex;
  align-items: center;
  gap: var(--s2);
}
</style>
