<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import { usePolling } from '../lib/poll'
import { attempt, clearErrors, me, openCardCount, reportError, settings } from '../state'
import PushToggle from './PushToggle.vue'

const router = useRouter()
const savingPause = ref(false)

const links = [
  { to: '/inbox', label: 'Inbox' },
  { to: '/work', label: 'Work' },
  { to: '/repositories', label: 'Repositories' },
  { to: '/devices', label: 'Devices' },
  { to: '/usage', label: 'Usage' },
  { to: '/decisions', label: 'Decisions' },
]

usePolling(async () => {
  // Both calls are tried, and each reports its own error.
  const [cards, current] = await Promise.all([
    attempt(() => api.cards('open')),
    attempt(() => api.settings()),
  ])
  if (cards) openCardCount.value = cards.length
  if (current && !savingPause.value) settings.value = current
  if (!me.value) me.value = (await attempt(() => api.me())) ?? null
})

async function setGlobalPause(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  savingPause.value = true
  try {
    settings.value = await api.putSettings({ global_pause: wanted })
  } catch (cause) {
    input.checked = !wanted
    reportError(cause)
  } finally {
    savingPause.value = false
  }
}

async function logout(): Promise<void> {
  try {
    await api.logout()
  } catch (cause) {
    reportError(cause)
    return
  }
  me.value = null
  settings.value = null
  openCardCount.value = null
  clearErrors()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <header class="app-header">
    <div class="bar">
      <RouterLink to="/inbox" class="brand" aria-label="Argus, go to the inbox">
        <svg viewBox="0 0 512 512" width="22" height="22" aria-hidden="true">
          <path
            d="M64 256c48-80 112-120 192-120s144 40 192 120c-48 80-112 120-192 120S112 336 64 256z"
            fill="none"
            stroke="currentColor"
            stroke-width="36"
            stroke-linejoin="round"
          />
          <circle cx="256" cy="256" r="64" fill="currentColor" />
        </svg>
        <span>Argus</span>
      </RouterLink>

      <nav class="nav" aria-label="Main">
        <RouterLink v-for="link in links" :key="link.to" :to="link.to">
          {{ link.label }}
          <span
            v-if="link.to === '/inbox' && openCardCount"
            class="count num"
            :aria-label="`${openCardCount} open cards`"
            >{{ openCardCount }}</span
          >
        </RouterLink>
      </nav>

      <div class="tools">
        <label class="switch" :class="{ on: settings?.global_pause }">
          <input
            type="checkbox"
            role="switch"
            :checked="settings?.global_pause ?? false"
            :disabled="settings === null || savingPause"
            @change="setGlobalPause"
          />
          <span>Pause all</span>
        </label>

        <details class="menu">
          <summary class="btn small">Menu</summary>
          <div class="menu-panel card stack">
            <p v-if="me" class="small">
              <strong>{{ me.name || me.subject }}</strong>
              <span v-if="me.email" class="muted"><br />{{ me.email }}</span>
            </p>
            <PushToggle />
            <button type="button" class="btn" @click="logout">Log out</button>
          </div>
        </details>
      </div>
    </div>

    <p v-if="settings?.global_pause" class="pause-strip" role="status">
      <strong>Global pause is on.</strong> No new step starts until you switch it off.
    </p>
  </header>
</template>

<style scoped>
.app-header {
  background: var(--surface);
  border-bottom: 1px solid var(--border);
}

.bar {
  max-width: 1120px;
  margin: 0 auto;
  padding: 8px 16px;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 18px;
}

.brand {
  display: inline-flex;
  align-items: center;
  gap: 7px;
  font-weight: 700;
  font-size: 1.05rem;
  color: var(--text);
  text-decoration: none;
}

.nav {
  display: flex;
  gap: 2px;
  flex: 1 1 auto;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: thin;
}

.nav a {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 7px 10px;
  border-radius: 6px;
  color: var(--muted);
  font-weight: 600;
  text-decoration: none;
  white-space: nowrap;
}

.nav a:hover {
  color: var(--text);
  background: var(--surface-2);
}

.nav a.router-link-active {
  color: var(--text);
  background: var(--surface-2);
}

.nav a:focus-visible {
  outline-offset: -2px;
}

.count {
  min-width: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--accent);
  color: var(--on-accent);
  font-size: 0.76rem;
  line-height: 20px;
  text-align: center;
}

.tools {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-left: auto;
}

.switch.on {
  color: var(--warn-text);
}

.menu {
  position: relative;
}

.menu > summary {
  list-style: none;
  margin: 0;
}

.menu > summary::-webkit-details-marker {
  display: none;
}

.menu-panel {
  position: absolute;
  right: 0;
  top: calc(100% + 6px);
  z-index: 30;
  width: min(280px, calc(100vw - 32px));
  box-shadow: 0 6px 24px rgb(0 0 0 / 0.18);
}

.pause-strip {
  padding: 7px 16px;
  text-align: center;
  background: var(--warn-bg);
  color: var(--warn-text);
  border-top: 1px solid var(--border);
}

/* Phone: brand and tools on the first line, the navigation scrolls on the second. */
@media (max-width: 760px) {
  .nav {
    order: 3;
    flex-basis: 100%;
    margin: 0 -6px;
  }
}
</style>
