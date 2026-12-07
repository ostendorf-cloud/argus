<script setup lang="ts">
// The frame around every view but the login: a sidebar on a wide screen, a top bar with a
// drawer on a narrow one, and the banners that must be visible everywhere.
import { computed, nextTick, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import { api } from '../api/client'
import { NARROW_QUERY, useMediaQuery } from '../lib/media'
import { usePolling } from '../lib/poll'
import { readPref, writePref } from '../lib/prefs'
import { attempt, me, openCardCount, savingPause, setGlobalPause, settings } from '../state'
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

const title = computed(() => (typeof route.meta.title === 'string' ? route.meta.title : 'Argus'))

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

// A new page starts at its top, and the drawer has done its job.
watch(
  () => route.fullPath,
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
    <a class="skip" href="#content">Skip to the content</a>

    <aside v-if="!narrow" class="sidebar" aria-label="Sidebar">
      <SidebarContent :collapsed="collapsed" :in-drawer="false" @toggle-collapse="toggleCollapse" />
    </aside>

    <ModalDialog
      v-else
      :open="drawerOpen"
      label="Navigation"
      side="left"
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
          aria-label="Open navigation"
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
        <p><strong>Global pause is on.</strong> No new step starts.</p>
        <button
          type="button"
          class="btn small"
          :disabled="savingPause"
          data-test="resume"
          @click="setGlobalPause(false)"
        >
          Resume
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
  width: 252px;
  border-right: 1px solid var(--border);
}

.collapsed .sidebar {
  width: 60px;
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
  gap: 8px;
  min-height: 52px;
  padding: 0 10px;
  border-bottom: 1px solid var(--border);
  background: var(--bg-side);
}

.topbar .icon-btn {
  position: relative;
}

.menu-dot {
  position: absolute;
  top: 6px;
  right: 5px;
  width: 8px;
  height: 8px;
  border-radius: 50%;
  background: var(--accent);
  box-shadow: 0 0 0 2px var(--bg-side);
}

.topbar-title {
  font-weight: 650;
  font-size: 1.02rem;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.pause-banner {
  flex: none;
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 6px 24px;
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

.narrow .pause-banner {
  padding: 6px 16px;
}

.skip {
  position: absolute;
  left: 8px;
  top: -48px;
  z-index: 50;
  padding: 8px 12px;
  border-radius: var(--radius-sm);
  background: var(--accent);
  color: var(--on-accent);
  font-weight: 600;
}

.skip:focus {
  top: 8px;
}
</style>
