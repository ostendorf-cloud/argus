<script setup lang="ts">
// The identity profiles of the user: a label, a git name, a git email and one signing key each.
// Exactly one profile is the default. A repository picks its profile when it is added.
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { api } from '../api/client'
import type { IdentityProfile, Profile, ProfileEmail, SigningKeyStatus } from '../api/types'
import { t, tn, type MessageKey } from '../i18n'
import { confirmation } from '../lib/confirm'
import { errorMessage, reportError } from '../state'

const props = defineProps<{ profiles: IdentityProfile[]; github: boolean }>()
const emit = defineEmits<{ changed: [profile: Profile] }>()

// null: no form. '': a new profile. Else the id of the profile in the form.
const editing = ref<string | null>(null)
const form = reactive({ label: '', git_name: '', git_email: '', signing_key: '' })
const problem = ref('')
const busy = ref(false)
const emails = ref<ProfileEmail[]>([])
const states = ref<SigningKeyStatus[]>([])

async function loadStates(): Promise<void> {
  try {
    states.value = (await api.signingKeys()).keys
  } catch {
    // The state of a key is a hint. The list works without it.
    states.value = []
  }
}

onMounted(async () => {
  await loadStates()
  if (props.github) {
    try {
      emails.value = (await api.profileEmails()).emails
    } catch {
      emails.value = []
    }
  }
})

// A changed key list means a changed state.
watch(
  () => props.profiles.map((entry) => entry.signing_key).join('|'),
  () => void loadStates(),
)

const stateKeys: Record<string, MessageKey> = {
  registered: 'profiles.keyRegistered',
  not_registered: 'profiles.keyNotRegistered',
  unavailable: 'profiles.keyUnavailable',
  unknown: 'profiles.keyUnknown',
}

function stateOf(entry: IdentityProfile): SigningKeyStatus | undefined {
  return entry.signing_key === '' ? undefined : states.value.find((status) => status.key === entry.signing_key)
}

function openForm(entry?: IdentityProfile): void {
  editing.value = entry ? entry.id : ''
  form.label = entry?.label ?? ''
  form.git_name = entry?.git_name ?? props.profiles.find((other) => other.default)?.git_name ?? ''
  form.git_email = entry?.git_email ?? ''
  form.signing_key = entry?.signing_key ?? ''
  problem.value = ''
  if (props.github && form.git_email === '') form.git_email = emails.value[0]?.email ?? ''
}

function closeForm(): void {
  editing.value = null
  problem.value = ''
}

async function save(): Promise<void> {
  if (busy.value || editing.value === null) return
  const body = {
    label: form.label.trim(),
    git_name: form.git_name.trim(),
    git_email: form.git_email.trim(),
    signing_key: form.signing_key.trim(),
  }
  if (body.label === '' || body.git_name === '' || !body.git_email.includes('@')) {
    problem.value = t('profiles.invalid')
    return
  }
  busy.value = true
  problem.value = ''
  try {
    const saved =
      editing.value === '' ? await api.createIdentity(body) : await api.putIdentity(editing.value, body)
    editing.value = null
    emit('changed', saved)
  } catch (cause) {
    problem.value = errorMessage(cause)
  } finally {
    busy.value = false
  }
}

async function run(action: () => Promise<Profile>): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    emit('changed', await action())
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

function makeDefault(entry: IdentityProfile): Promise<void> {
  return run(() => api.defaultIdentity(entry.id))
}

async function remove(entry: IdentityProfile): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.profileDelete.title', { label: entry.label }),
    message: t('confirm.profileDelete.text'),
    confirmLabel: t('confirm.profileDelete.action'),
    destructive: true,
  })
  if (!sure) return
  await run(() => api.deleteIdentity(entry.id))
}

// The click on this button is the confirmation. Nothing is added to the account without it.
async function registerKey(entry: IdentityProfile): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    await api.registerSigningKey({ key: entry.signing_key, profile_id: entry.id })
    await loadStates()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

const noKeyHint = computed(() => props.profiles.some((entry) => entry.signing_key !== ''))
</script>

<template>
  <div class="stack" data-test="identity-profiles">
    <ul class="profiles">
      <li v-for="entry in profiles" :key="entry.id" class="profile stack" data-test="profile-row">
        <div class="row spread">
          <strong data-test="profile-label">{{ entry.label }}</strong>
          <span v-if="entry.default" class="badge good" data-test="profile-default">{{ t('profiles.default') }}</span>
        </div>
        <p class="small" data-test="profile-identity">{{ entry.git_name }} &lt;{{ entry.git_email }}&gt;</p>
        <p class="small muted" data-test="profile-key">
          <template v-if="entry.signing_key !== ''">{{ t('profiles.keyOf', { fingerprint: entry.fingerprint }) }}</template>
          <template v-else>{{ t('profiles.deviceKey') }}</template>
          <template v-if="stateOf(entry)">
            {{ ' ' }}
            <span class="badge" :class="stateOf(entry)?.state === 'registered' ? 'good' : 'neutral'" data-test="profile-key-state">
              {{ t(stateKeys[stateOf(entry)?.state ?? 'unknown'] ?? 'profiles.keyUnknown') }}
            </span>
          </template>
        </p>
        <p v-if="stateOf(entry)?.state === 'unavailable'" class="muted small" data-test="profile-key-manual">
          {{ github ? t('profiles.keyManualGitHub') : t('profiles.keyManual') }}
        </p>
        <p class="small muted">{{ tn('count.repositories', entry.repositories) }}</p>
        <div class="row">
          <button type="button" class="btn small" data-test="profile-edit" :disabled="busy" @click="openForm(entry)">
            {{ t('profiles.edit') }}
          </button>
          <button
            v-if="!entry.default"
            type="button"
            class="btn small"
            data-test="profile-make-default"
            :disabled="busy"
            @click="makeDefault(entry)"
          >
            {{ t('profiles.makeDefault') }}
          </button>
          <button
            v-if="stateOf(entry)?.can_register"
            type="button"
            class="btn small primary"
            data-test="profile-register-key"
            :disabled="busy"
            @click="registerKey(entry)"
          >
            {{ t('profiles.registerKey') }}
          </button>
          <button
            v-if="!entry.default"
            type="button"
            class="btn small danger"
            data-test="profile-delete"
            :disabled="busy"
            @click="remove(entry)"
          >
            {{ t('profiles.delete') }}
          </button>
        </div>
      </li>
    </ul>

    <form v-if="editing !== null" class="stack" data-test="profile-form" novalidate @submit.prevent="save">
      <div class="field">
        <label for="profile-label">{{ t('profiles.label') }}</label>
        <input id="profile-label" v-model="form.label" type="text" maxlength="64" data-test="profile-label-input" />
      </div>
      <div class="field">
        <label for="profile-name">{{ t('identity.name') }}</label>
        <input id="profile-name" v-model="form.git_name" type="text" autocomplete="off" data-test="profile-name-input" />
      </div>
      <div class="field">
        <label for="profile-email">{{ t('identity.email') }}</label>
        <select v-if="github && emails.length > 0" id="profile-email" v-model="form.git_email" data-test="profile-email-select">
          <option v-for="entry in emails" :key="entry.email" :value="entry.email">{{ entry.email }}</option>
        </select>
        <input
          v-else
          id="profile-email"
          v-model="form.git_email"
          type="text"
          inputmode="email"
          autocomplete="off"
          data-test="profile-email-input"
        />
        <p class="hint">{{ github ? t('profiles.emailHintGitHub') : t('identity.emailHint') }}</p>
      </div>
      <div class="field">
        <label for="profile-key">{{ t('profiles.key') }}</label>
        <textarea
          id="profile-key"
          v-model="form.signing_key"
          rows="3"
          spellcheck="false"
          autocapitalize="off"
          placeholder="ssh-ed25519 AAAA..."
          data-test="profile-key-input"
        ></textarea>
        <p class="hint">{{ t('profiles.keyHint') }}</p>
      </div>
      <p v-if="problem !== ''" class="form-error" role="alert" data-test="profile-problem">{{ problem }}</p>
      <div class="row">
        <button type="submit" class="btn primary" :disabled="busy" data-test="profile-save">{{ t('action.save') }}</button>
        <button type="button" class="btn" :disabled="busy" @click="closeForm">{{ t('action.cancel') }}</button>
      </div>
    </form>
    <div v-else>
      <button type="button" class="btn" data-test="profile-add" @click="openForm()">{{ t('profiles.add') }}</button>
    </div>
    <p v-if="noKeyHint" class="muted small">{{ t('profiles.deviceNote') }}</p>
  </div>
</template>

<style scoped>
.profiles {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s3);
}

.profile {
  padding: var(--s3) var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
}
</style>
