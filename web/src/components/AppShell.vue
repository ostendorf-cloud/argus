<script setup lang="ts">
// The frame around every view but the login: a sidebar on a wide screen, a top bar with a
// drawer on a narrow one, and the banners that must be visible everywhere.
import { computed, nextTick, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import { locale, lp, t } from '../i18n'
import { NARROW_QUERY, useMediaQuery } from '../lib/media'
import { navigate, signInAgainPath } from '../lib/navigate'
import { usePolling } from '../lib/poll'
import { readPref, writePref } from '../lib/prefs'
import {
  attempt,
  ensureOwnerLocale,
  intakeNewCount,
  me,
  openCardCount,
  savingPause,
  setGlobalPause,
  settings,
} from '../state'
import AppIcon from './AppIcon.vue'
import ErrorBanner from './ErrorBanner.vue'
import ModalDialog from './ModalDialog.vue'
import SetupFlow from './SetupFlow.vue'
import SidebarContent from './SidebarContent.vue'

const SIDEBAR_KEY = 'argus.sidebar'

const route = useRoute()
const narrow = useMediaQuery(NARROW_QUERY)
const collapsed = ref(readPref(SIDEBAR_KEY) === 'collapsed')
const drawerOpen = ref(false)
const scroller = ref<HTMLElement | null>(null)
const menuButton = ref<HTMLButtonElement | null>(null)

const title = computed(() => (route.meta.titleKey ? t(route.meta.titleKey) : 'Argus'))

// The setup comes first: while the profile lacks the name, the email or the token, the views
// give way to the setup flow. The devices, the profile and the settings stay open, so a
// device can be enrolled before or after the setup. A server that says nothing about the
// setup counts as complete.
const SETUP_FREE = new Set(['devices', 'profile', 'settings'])
const needsSetup = computed(() => me.value?.setup_complete === false && !SETUP_FREE.has(String(route.name)))
// The notice for a rejected token. During the setup the flow itself asks for the token.
const tokenBroken = computed(() => me.value?.account_state === 'reauth' && me.value.setup_complete)

usePolling(async () => {
  // The calls are tried, and each reports its own error. The user is read every time: the
  // state of the account changes when GitHub rejects the token.
  const [cards, current, who] = await Promise.all([
    attempt(() => api.cards('open')),
    attempt(() => api.settings()),
    attempt(() => api.me()),
  ])
  if (cards) openCardCount.value = cards.length
  if (current && !savingPause.value) settings.value = current
  if (who) me.value = who
  // The badge of the intake is a hint. A server without the route or a failed call shows none.
  try {
    intakeNewCount.value = (await api.intakeSummary()).new
  } catch {
    intakeNewCount.value = null
  }
  await ensureOwnerLocale(locale.value)
})

// A full page navigation: the server sends the browser to GitHub and back to this page.
function signInAgain(): void {
  navigate(signInAgainPath())
}

function toggleCollapse(): void {
  collapsed.value = !collapsed.value
  writePref(SIDEBAR_KEY, collapsed.value ? 'collapsed' : null)
}

async function closeDrawer(): Promise<void> {
  if (!drawerOpen.value) return
  drawerOpen.value = false
  // The browser gives the focus back by itself. This covers the cases where it does not.
  await nextTick()
  if (document.activeElement === document.body) menuButton.value?.focus()
}

// A new page starts at its top, and the drawer has done its job. A new language or a
// jump to a heading is the same page: neither scrolls it back.
watch(
  () => `${String(route.name)}|${String(route.params.id ?? '')}`,
  () => {
    void closeDrawer()
    if (scroller.value) scroller.value.scrollTop = 0
  },
)

// The drawer makes no sense on a wide screen.
watch(narrow, (isNarrow) => {
  if (!isNarrow) drawerOpen.value = false
})
</script>

<template>
  <div class="shell" :class="{ narrow, collapsed: collapsed && !narrow }">
    <a class="skip" href="#content">{{ t('shell.skip') }}</a>

    <aside v-if="!narrow" class="sidebar" :aria-label="t('shell.sidebar')">
      <SidebarContent :collapsed="collapsed" :in-drawer="false" @toggle-collapse="toggleCollapse" />
    </aside>

    <ModalDialog
      v-else
      :open="drawerOpen"
      :label="t('shell.navigation')"
      placement="left"
      :titled="false"
      data-test="drawer"
      @close="closeDrawer"
    >
      <SidebarContent :collapsed="false" :in-drawer="true" @close-drawer="closeDrawer" />
    </ModalDialog>

    <div class="main">
      <header v-if="narrow" class="topbar">
        <button
          ref="menuButton"
          type="button"
          class="icon-btn"
          :aria-label="t('shell.openNavigation')"
          :title="t('shell.openNavigation')"
          aria-haspopup="dialog"
          :aria-expanded="drawerOpen"
          data-test="menu"
          @click="drawerOpen = true"
        >
          <AppIcon name="menu" />
          <span v-if="openCardCount || intakeNewCount" class="menu-dot" aria-hidden="true"></span>
        </button>
        <p class="topbar-title">{{ title }}</p>
      </header>

      <div v-if="settings?.global_pause" class="pause-banner" role="status" data-test="pause-banner">
        <AppIcon name="pause" :size="18" />
        <p>
          <strong>{{ t('pause.bannerTitle') }}</strong> {{ t('pause.bannerText') }}
        </p>
        <button
          type="button"
          class="btn small"
          :disabled="savingPause"
          data-test="resume"
          @click="setGlobalPause(false)"
        >
          {{ t('action.resume') }}
        </button>
      </div>

      <!-- GitHub rejects the token. Nothing runs for this account until a new one is stored. -->
      <div v-if="tokenBroken" class="token-banner" role="alert" data-test="token-banner">
        <AppIcon name="alert" :size="18" />
        <p v-if="me?.kind === 'github'">
          <strong>{{ t('token.brokenGitHubTitle') }}</strong> {{ t('token.brokenGitHubText') }}
        </p>
        <p v-else>
          <strong>{{ t('token.brokenTitle') }}</strong> {{ t('token.brokenText') }}
        </p>
        <button v-if="me?.kind === 'github'" type="button" class="btn small" data-test="token-banner-signin" @click="signInAgain">
          {{ t('token.signInAgain') }}
        </button>
        <RouterLink v-else class="btn small" :to="lp('/profile')" data-test="token-banner-link">
          {{ t('token.brokenAction') }}
        </RouterLink>
      </div>

      <ErrorBanner />

      <main id="content" ref="scroller" class="scroller" tabindex="-1">
        <SetupFlow v-if="needsSetup" />
        <slot v-else />
      </main>
    </div>
  </div>
</template>

<style scoped>
.shell {
  display: flex;
  height: 100dvh;
  overflow: hidden;
}

.sidebar {
  position: relative;
  z-index: 10;
  flex: none;
  width: 260px;
  border-right: 1px solid var(--border);
}

.collapsed .sidebar {
  width: 68px;
}

.main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
}

.scroller {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}

.scroller:focus {
  outline: none;
}

.topbar {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--s2);
  min-height: 56px;
  padding: 0 var(--s3);
  border-bottom: 1px solid var(--border);
  background: var(--bg-side);
}

.topbar .icon-btn {
  position: relative;
}

.menu-dot {
  position: absolute;
  top: 8px;
  right: 7px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--accent);
  box-shadow: 0 0 0 2px var(--bg-side);
}

.topbar-title {
  font-weight: 650;
  font-size: 1.08rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pause-banner {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--s3);
  padding: var(--s2) var(--page-x);
  background: var(--warn-bg);
  color: var(--warn-text);
  border-bottom: 1px solid var(--border);
}

.pause-banner p,
.token-banner p {
  flex: 1;
  min-width: 0;
}

.pause-banner .btn,
.token-banner .btn {
  flex: none;
}

.token-banner {
  flex: none;
  display: flex;
  align-items: center;
  gap: var(--s3);
  padding: var(--s2) var(--page-x);
  background: var(--warn-bg);
  color: var(--warn-text);
  border-bottom: 1px solid var(--border);
}

.skip {
  position: absolute;
  left: 8px;
  top: -64px;
  z-index: 50;
  padding: var(--s2) var(--s3);
  border-radius: var(--radius-sm);
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
}

.skip:focus {
  top: 8px;
}
</style>
