<script setup lang="ts">
// Your profile: who the commits are from, and the GitHub token Argus works with. A user who
// signed in with GitHub gets both from the account and the login: there is nothing to type.
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { Profile } from '../api/types'
import ConfigRepoCard from '../components/ConfigRepoCard.vue'
import GitHubIdentityForm from '../components/GitHubIdentityForm.vue'
import IdentityForm from '../components/IdentityForm.vue'
import IdentityProfiles from '../components/IdentityProfiles.vue'
import LoadFailed from '../components/LoadFailed.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import TokenForm from '../components/TokenForm.vue'
import TokenHelp from '../components/TokenHelp.vue'
import { t, tn } from '../i18n'
import { confirmation } from '../lib/confirm'
import { formatDateTime } from '../lib/format'
import { navigate, signInAgainPath } from '../lib/navigate'
import { attempt, me, refreshMe, reportError } from '../state'

const profile = ref<Profile | null>(null)
const identitySaved = ref(false)
const tokenSaved = ref(false)
const removing = ref(false)

const failed = ref(false)

async function load(): Promise<void> {
  const loaded = await attempt(() => api.profile())
  failed.value = loaded === undefined
  profile.value = loaded ?? null
}

function retry(): void {
  failed.value = false
  void load()
}
onMounted(load)

const github = computed(() => me.value?.kind === 'github')
const token = computed(() => profile.value?.token ?? null)
const kindText = computed(() => {
  if (token.value?.kind === 'oauth') return t('token.kindOAuth')
  return token.value?.kind === 'fine_grained' ? t('token.kindFine') : t('token.kindClassic')
})
const wayText = computed(() => {
  if (me.value?.kind === 'github') return t('profile.wayGitHub')
  return me.value?.kind === 'oidc' ? t('profile.wayOidc') : t('profile.wayOwner')
})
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
  if (removing.value) return
  const sure = await confirmation.ask({
    title: t('confirm.tokenRemove.title'),
    message: t('confirm.tokenRemove.text'),
    confirmLabel: t('confirm.tokenRemove.action'),
    destructive: true,
  })
  if (!sure) return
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

// A full page navigation: the server sends the browser to GitHub and back to this page.
function signInAgain(): void {
  navigate(signInAgainPath())
}
</script>

<template>
  <PageHeader
    :title="t('nav.profile')"
    :description="github ? t('profile.descriptionGitHub') : t('profile.description')"
    width="narrow"
  />
  <div class="page narrow">
    <section class="card stack" aria-labelledby="profile-account" data-test="profile-account">
      <h2 id="profile-account">{{ t('profile.accountTitle') }}</h2>
      <dl class="facts">
        <div>
          <dt>{{ t('profile.accountName') }}</dt>
          <dd data-test="account-name">{{ me?.name || me?.subject || '' }}</dd>
        </div>
        <div v-if="github && token">
          <dt>{{ t('token.account') }}</dt>
          <dd data-test="account-login">{{ token.login }}</dd>
        </div>
        <div v-if="github">
          <dt>{{ t('profile.githubId') }}</dt>
          <dd data-test="account-id">{{ me?.subject }}</dd>
        </div>
        <div>
          <dt>{{ t('profile.accountWay') }}</dt>
          <dd data-test="account-way">{{ wayText }}</dd>
        </div>
      </dl>
    </section>

    <LoadFailed v-if="failed" @retry="retry" />
    <SkeletonList v-else-if="profile === null" :rows="3" />

    <template v-else>
    <section class="card stack" aria-labelledby="profile-identity">
      <h2 id="profile-identity">{{ t('profile.identityTitle') }}</h2>
      <template v-if="github">
        <p class="muted">{{ t('profile.identityGitHubText') }}</p>
        <GitHubIdentityForm :profile="profile" @saved="onIdentity" />
      </template>
      <template v-else>
        <p class="muted">{{ t('profile.identityText') }}</p>
        <IdentityForm :profile="profile" @saved="onIdentity" />
      </template>
      <p v-if="identitySaved" class="muted" role="status" data-test="identity-saved">{{ t('profile.saved') }}</p>
    </section>

    <section class="card stack" aria-labelledby="profile-identities" data-test="profile-identities">
      <h2 id="profile-identities">{{ t('profiles.title') }}</h2>
      <p class="muted">{{ t('profiles.text') }}</p>
      <IdentityProfiles
        v-if="profile"
        :profiles="profile.profiles"
        :github="github"
        @changed="onIdentity"
      />
    </section>

    <section class="card stack" aria-labelledby="profile-token" data-test="profile-token">
      <h2 id="profile-token">{{ github ? t('profile.tokenTitleGitHub') : t('profile.tokenTitle') }}</h2>

      <template v-if="me?.account_state === 'reauth' && (token || github)">
        <p class="form-error" role="alert" data-test="token-rejected">
          {{ github ? t('token.brokenGitHubText') : t('token.brokenText') }}
        </p>
        <div v-if="github">
          <button type="button" class="btn primary" data-test="sign-in-again" @click="signInAgain">
            {{ t('token.signInAgain') }}
          </button>
        </div>
      </template>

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
          <div v-if="token.kind === 'classic' || token.kind === 'oauth'">
            <dt>{{ token.kind === 'oauth' ? t('token.scopesGranted') : t('token.scopes') }}</dt>
            <dd data-test="token-scopes">
              {{ token.scopes.length > 0 ? token.scopes.join(', ') : t('token.noScopes') }}
            </dd>
          </div>
          <div v-if="token.kind !== 'oauth'">
            <dt>{{ t('token.reach') }}</dt>
            <dd data-test="token-reach">{{ reach }}</dd>
          </div>
          <div>
            <dt>{{ t('token.checked') }}</dt>
            <dd>{{ formatDateTime(token.verified_at) }}</dd>
          </div>
        </dl>
        <p class="muted small">{{ github ? t('token.storedGitHubText') : t('token.storedText') }}</p>
        <p v-if="token.kind === 'oauth' && !token.scopes.includes('write:ssh_signing_key')" class="muted small" data-test="signing-key-unavailable">
          {{ t('token.noSigningKey') }}
        </p>
      </template>
      <p v-else-if="!github" class="muted" data-test="token-none">{{ t('token.none') }}</p>

      <template v-if="!github">
        <TokenHelp />
        <TokenForm :submit-label="token ? t('token.replace') : t('token.save')" @saved="onToken" />
        <p v-if="tokenSaved" class="muted" role="status" data-test="token-saved">{{ t('token.saved') }}</p>

        <div v-if="token">
          <button type="button" class="btn danger small" :disabled="removing" data-test="token-remove" @click="removeToken">
            {{ t('token.remove') }}
          </button>
        </div>
      </template>
    </section>
    </template>

    <ConfigRepoCard />
  </div>
</template>
