<script setup lang="ts">
// The frame around every view but the login: a sidebar on a wide screen, a top bar with a
// drawer on a narrow one, and the banners that must be visible everywhere.
import { computed, nextTick, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import { locale, t } from '../i18n'
import { NARROW_QUERY, useMediaQuery } from '../lib/media'
import { usePolling } from '../lib/poll'
import { readPref, writePref } from '../lib/prefs'
import { attempt, ensureOwnerLocale, me, openCardCount, savingPause, setGlobalPause, settings } from '../state'
import AppIcon from './AppIcon.vue'
import ErrorBanner from './ErrorBanner.vue'
import ModalDialog from './ModalDialog.vue'
import SidebarContent from './SidebarContent.vue'

const SIDEBAR_KEY = 'argus.sidebar'

const route = useRoute()
const narrow = useMediaQuery(NARROW_QUERY)
const collapsed = ref(readPref(SIDEBAR_KEY) === 'collapsed')
const drawerOpen = ref(false)
const scroller = ref<HTMLElement | null>(null)
const menuButton = ref<HTMLButtonElement | null>(null)

const title = computed(() => (route.meta.titleKey ? t(route.meta.titleKey) : 'Argus'))

usePolling(async () => {
  // Both calls are tried, and each reports its own error.
  const [cards, current] = await Promise.all([
    attempt(() => api.cards('open')),
    attempt(() => api.settings()),
  ])
  if (cards) openCardCount.value = cards.length
  if (current && !savingPause.value) settings.value = current
  if (!me.value) me.value = (await attempt(() => api.me())) ?? null
  await ensureOwnerLocale(locale.value)
})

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
          aria-haspopup="dialog"
          :aria-expanded="drawerOpen"
          data-test="menu"
          @click="drawerOpen = true"
        >
          <AppIcon name="menu" />
          <span v-if="openCardCount" class="menu-dot" aria-hidden="true"></span>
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

      <ErrorBanner />

      <main id="content" ref="scroller" class="scroller" tabindex="-1">
        <slot />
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

.pause-banner p {
  flex: 1;
  min-width: 0;
}

.pause-banner .btn {
  flex: none;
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
