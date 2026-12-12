<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { AuthConfig } from '../api/types'
import LanguageChoice from '../components/LanguageChoice.vue'
import LogoMark from '../components/LogoMark.vue'
import { lp, t } from '../i18n'
import { navigate, returnPath } from '../lib/navigate'
import { clearErrors, errorMessage } from '../state'

const router = useRouter()
const route = useRoute()

const config = ref<AuthConfig | null>(null)
const configError = ref('')
const token = ref('')
const tokenError = ref('')
const busy = ref(false)

async function loadConfig(): Promise<void> {
  configError.value = ''
  try {
    config.value = await api.authConfig()
  } catch (cause) {
    configError.value = errorMessage(cause)
  }
}

onMounted(loadConfig)

// A full page navigation: the server redirects to the identity provider.
function oidcLogin(): void {
  window.location.assign('/auth/login')
}

// A full page navigation: the server redirects to GitHub.
function githubLogin(): void {
  navigate('/auth/github/login')
}

async function submitToken(): Promise<void> {
  if (token.value === '' || busy.value) return
  busy.value = true
  tokenError.value = ''
  try {
    await api.tokenLogin({ token: token.value })
    token.value = ''
    clearErrors()
    await router.replace(returnPath(route.query.next) ?? lp('/inbox'))
  } catch (cause) {
    tokenError.value = errorMessage(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="login">
    <div class="card stack">
      <h1 class="brand"><LogoMark :size="32" /> Argus</h1>

      <p v-if="config === null && configError === ''" class="muted" role="status">
        {{ t('login.loading') }}
      </p>

      <div v-if="configError !== ''" class="stack">
        <p class="form-error" role="alert">{{ configError }}</p>
        <button type="button" class="btn" @click="loadConfig">{{ t('action.retry') }}</button>
      </div>

      <template v-if="config">
        <button v-if="config.github" type="button" class="btn primary" data-test="login-github" @click="githubLogin">
          {{ t('login.github') }}
        </button>

        <button v-if="config.oidc" type="button" class="btn primary" @click="oidcLogin">
          {{ t('login.submit') }}
        </button>

        <p v-if="config.oidc && config.token" class="muted small or">{{ t('login.or') }}</p>

        <form v-if="config.token" class="stack" @submit.prevent="submitToken">
          <div class="field">
            <label for="login-token">{{ t('login.token') }}</label>
            <input
              id="login-token"
              v-model="token"
              type="password"
              autocomplete="current-password"
              required
              :disabled="busy"
            />
          </div>
          <p v-if="tokenError !== ''" class="form-error" role="alert">{{ tokenError }}</p>
          <button
            type="submit"
            class="btn"
            :class="{ primary: !config.oidc }"
            :disabled="busy || token === ''"
          >
            {{ t('login.submitToken') }}
          </button>
        </form>

        <p v-if="!config.github && !config.oidc && !config.token" class="form-error" role="alert">
          {{ t('login.noMethod') }}
        </p>
      </template>

      <div class="language">
        <LanguageChoice />
      </div>
    </div>
  </div>
</template>

<style scoped>
.login {
  min-height: 100dvh;
  display: grid;
  place-items: center;
  padding: var(--s4);
  background: var(--bg-side);
}

.login .card {
  width: min(100%, 400px);
  padding: var(--s7);
  gap: var(--s5);
}

.brand {
  display: flex;
  align-items: center;
  gap: var(--s3);
  font-size: 1.5rem;
}

.or {
  text-align: center;
}

.language {
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}
</style>
