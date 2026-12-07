<script setup lang="ts">
import { onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import type { AuthConfig } from '../api/types'
import LogoMark from '../components/LogoMark.vue'
import { clearErrors, errorMessage } from '../state'

const router = useRouter()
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

async function submitToken(): Promise<void> {
  if (token.value === '' || busy.value) return
  busy.value = true
  tokenError.value = ''
  try {
    await api.tokenLogin({ token: token.value })
    token.value = ''
    clearErrors()
    await router.replace('/inbox')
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
      <h1 class="brand"><LogoMark :size="30" /> Argus</h1>

      <p v-if="config === null && configError === ''" class="muted" role="status">
        Loading the login options.
      </p>

      <div v-if="configError !== ''" class="stack">
        <p class="error" role="alert">{{ configError }}</p>
        <button type="button" class="btn" @click="loadConfig">Try again</button>
      </div>

      <template v-if="config">
        <button v-if="config.oidc" type="button" class="btn primary" @click="oidcLogin">
          Log in
        </button>

        <p v-if="config.oidc && config.token" class="muted small or">or</p>

        <form v-if="config.token" class="stack" @submit.prevent="submitToken">
          <div class="field">
            <label for="login-token">Access token</label>
            <input
              id="login-token"
              v-model="token"
              type="password"
              autocomplete="current-password"
              required
              :disabled="busy"
            />
          </div>
          <p v-if="tokenError !== ''" class="error" role="alert">{{ tokenError }}</p>
          <button
            type="submit"
            class="btn"
            :class="{ primary: !config.oidc }"
            :disabled="busy || token === ''"
          >
            Log in with token
          </button>
        </form>

        <p v-if="!config.oidc && !config.token" class="error" role="alert">
          The server offers no way to log in. Check its configuration.
        </p>
      </template>
    </div>
  </div>
</template>

<style scoped>
.login {
  min-height: 100dvh;
  display: grid;
  place-items: center;
  padding: 16px;
  background: var(--bg-side);
}

.login .card {
  width: min(100%, 360px);
  padding: 24px;
  gap: 16px;
}

.brand {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 1.35rem;
}

.or {
  text-align: center;
}

.error {
  color: var(--bad-text);
  background: var(--bad-bg);
  padding: 8px 10px;
  border-radius: 6px;
}
</style>
