<script setup lang="ts">
// Your profile: who the commits are from, and the GitHub token Argus works with.
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { Profile } from '../api/types'
import IdentityForm from '../components/IdentityForm.vue'
import PageHeader from '../components/PageHeader.vue'
import TokenForm from '../components/TokenForm.vue'
import TokenHelp from '../components/TokenHelp.vue'
import { t, tn } from '../i18n'
import { formatDateTime } from '../lib/format'
import { attempt, me, refreshMe, reportError } from '../state'

const profile = ref<Profile | null>(null)
const identitySaved = ref(false)
const tokenSaved = ref(false)
const removing = ref(false)

async function load(): Promise<void> {
  profile.value = (await attempt(() => api.profile())) ?? null
}
onMounted(load)

const token = computed(() => profile.value?.token ?? null)
const kindText = computed(() =>
  token.value?.kind === 'fine_grained' ? t('token.kindFine') : t('token.kindClassic'),
)
const reach = computed(() => {
  if (token.value === null) return ''
  const count = tn('count.repositories', token.value.repositories)
  return token.value.repositories_truncated ? t('token.reachMore', { count }) : count
})

async function onIdentity(saved: Profile): Promise<void> {
  profile.value = saved
  identitySaved.value = true
  await refreshMe()
}

async function onToken(saved: Profile): Promise<void> {
  profile.value = saved
  tokenSaved.value = true
  await refreshMe()
}

async function removeToken(): Promise<void> {
  if (removing.value || !window.confirm(t('token.removeConfirm'))) return
  removing.value = true
  try {
    profile.value = await api.deleteToken()
    tokenSaved.value = false
    await refreshMe()
  } catch (cause) {
    reportError(cause)
  } finally {
    removing.value = false
  }
}
</script>

<template>
  <PageHeader :title="t('nav.profile')" :description="t('profile.description')" width="narrow" />
  <div class="page narrow">
    <section class="card stack" aria-labelledby="profile-account" data-test="profile-account">
      <h2 id="profile-account">{{ t('profile.accountTitle') }}</h2>
      <dl class="facts">
        <div>
          <dt>{{ t('profile.accountName') }}</dt>
          <dd data-test="account-name">{{ me?.name || me?.subject || '' }}</dd>
        </div>
        <div>
          <dt>{{ t('profile.accountWay') }}</dt>
          <dd data-test="account-way">{{ me?.kind === 'oidc' ? t('profile.wayOidc') : t('profile.wayOwner') }}</dd>
        </div>
      </dl>
    </section>

    <section class="card stack" aria-labelledby="profile-identity">
      <h2 id="profile-identity">{{ t('profile.identityTitle') }}</h2>
      <p class="muted">{{ t('profile.identityText') }}</p>
      <IdentityForm :profile="profile" @saved="onIdentity" />
      <p v-if="identitySaved" class="muted" role="status" data-test="identity-saved">{{ t('profile.saved') }}</p>
    </section>

    <section class="card stack" aria-labelledby="profile-token" data-test="profile-token">
      <h2 id="profile-token">{{ t('profile.tokenTitle') }}</h2>

      <p v-if="me?.account_state === 'reauth' && token" class="form-error" role="alert" data-test="token-rejected">
        {{ t('token.brokenText') }}
      </p>

      <template v-if="token">
        <dl class="facts" data-test="token-facts">
          <div>
            <dt>{{ t('token.account') }}</dt>
            <dd data-test="token-login">{{ token.login }}</dd>
          </div>
          <div>
            <dt>{{ t('token.kind') }}</dt>
            <dd data-test="token-kind">{{ kindText }}</dd>
          </div>
          <div v-if="token.kind === 'classic'">
            <dt>{{ t('token.scopes') }}</dt>
            <dd data-test="token-scopes">
              {{ token.scopes.length > 0 ? token.scopes.join(', ') : t('token.noScopes') }}
            </dd>
          </div>
          <div>
            <dt>{{ t('token.reach') }}</dt>
            <dd data-test="token-reach">{{ reach }}</dd>
          </div>
          <div>
            <dt>{{ t('token.checked') }}</dt>
            <dd>{{ formatDateTime(token.verified_at) }}</dd>
          </div>
        </dl>
        <p class="muted small">{{ t('token.storedText') }}</p>
      </template>
      <p v-else class="muted" data-test="token-none">{{ t('token.none') }}</p>

      <TokenHelp />
      <TokenForm :submit-label="token ? t('token.replace') : t('token.save')" @saved="onToken" />
      <p v-if="tokenSaved" class="muted" role="status" data-test="token-saved">{{ t('token.saved') }}</p>

      <div v-if="token">
        <button type="button" class="btn danger small" :disabled="removing" data-test="token-remove" @click="removeToken">
          {{ t('token.remove') }}
        </button>
      </div>
    </section>
  </div>
</template>
