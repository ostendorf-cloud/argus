<script setup lang="ts">
// The setup that comes first after the login: who the commits are from, then the GitHub
// token. Until both are done, the server refuses to create repositories and work items.
// Devices can be enrolled at any time, so the flow does not block them.
//
// A user who signed in with GitHub has nothing to type: the identity comes from the account and
// the token from the login. The flow is one short step that shows the email for the commits.
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { Profile } from '../api/types'
import { lp, t } from '../i18n'
import { attempt, me, refreshMe } from '../state'
import GitHubIdentityForm from './GitHubIdentityForm.vue'
import IdentityForm from './IdentityForm.vue'
import TokenForm from './TokenForm.vue'
import TokenHelp from './TokenHelp.vue'

const profile = ref<Profile | null>(null)
const loaded = ref(false)
// The step the user sees. It starts at the first one that is not done.
const step = ref<1 | 2>(1)
const github = computed(() => me.value?.kind === 'github')

onMounted(async () => {
  profile.value = (await attempt(() => api.profile())) ?? null
  if (profile.value && profile.value.git_name !== '' && profile.value.git_email !== '') step.value = 2
  loaded.value = true
})

const heading = computed(() => (step.value === 1 ? t('setup.identityTitle') : t('setup.tokenTitle')))

function identitySaved(saved: Profile): void {
  profile.value = saved
  step.value = 2
}

async function tokenSaved(saved: Profile): Promise<void> {
  profile.value = saved
  // The shell shows the views again as soon as the server says the setup is complete.
  await refreshMe()
}
</script>

<template>
  <div class="page narrow" data-test="setup-flow">
    <section v-if="github" class="card stack" aria-labelledby="setup-title" data-test="setup-github">
      <h1 id="setup-title">{{ t('setup.githubTitle') }}</h1>
      <p class="muted">{{ t('setup.githubText') }}</p>
      <p v-if="!loaded" class="muted" role="status">{{ t('state.loading') }}</p>
      <GitHubIdentityForm v-else :profile="profile" :submit-label="t('setup.githubConfirm')" @saved="tokenSaved" />
      <p class="muted small">
        {{ t('setup.devicesText') }}
        <RouterLink :to="lp('/devices')" data-test="setup-devices">{{ t('nav.devices') }}</RouterLink>
      </p>
    </section>

    <section v-else class="card stack" aria-labelledby="setup-title">
      <p class="muted small" data-test="setup-step">{{ t('setup.step', { step: String(step), total: '2' }) }}</p>
      <h1 id="setup-title">{{ t('setup.title') }}</h1>
      <p class="muted">{{ t('setup.text') }}</p>

      <p v-if="!loaded" class="muted" role="status">{{ t('state.loading') }}</p>
      <template v-else>
        <h2>{{ heading }}</h2>
        <template v-if="step === 1">
          <p>{{ t('setup.identityText') }}</p>
          <IdentityForm :profile="profile" :submit-label="t('setup.next')" @saved="identitySaved" />
        </template>
        <template v-else>
          <TokenHelp />
          <TokenForm :submit-label="t('setup.finish')" @saved="tokenSaved" />
          <div>
            <button type="button" class="btn ghost small" data-test="setup-back" @click="step = 1">
              {{ t('setup.back') }}
            </button>
          </div>
        </template>
      </template>

      <p class="muted small">
        {{ t('setup.devicesText') }}
        <RouterLink :to="lp('/devices')" data-test="setup-devices">{{ t('nav.devices') }}</RouterLink>
      </p>
    </section>
  </div>
</template>
