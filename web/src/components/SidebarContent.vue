<script setup lang="ts">
// What the sidebar shows. The shell puts it into the fixed sidebar on a wide screen and
// into the drawer on a narrow one.
import { useRoute } from 'vue-router'
import { lp, t, tn, type MessageKey } from '../i18n'
import { intakeNewCount, openCardCount } from '../state'
import AccountMenu from './AccountMenu.vue'
import AppIcon, { type IconName } from './AppIcon.vue'
import LogoMark from './LogoMark.vue'

const props = defineProps<{ collapsed: boolean; inDrawer: boolean }>()
const emit = defineEmits<{ toggleCollapse: []; closeDrawer: [] }>()

const route = useRoute()

const links: { to: string; label: MessageKey; icon: IconName }[] = [
  { to: '/inbox', label: 'nav.inbox', icon: 'inbox' },
  { to: '/intake', label: 'nav.intake', icon: 'intake' },
  { to: '/work', label: 'nav.work', icon: 'work' },
  { to: '/repositories', label: 'nav.repositories', icon: 'repositories' },
  { to: '/devices', label: 'nav.devices', icon: 'devices' },
  { to: '/usage', label: 'nav.usage', icon: 'usage' },
  { to: '/decisions', label: 'nav.decisions', icon: 'decisions' },
  { to: '/knowledge', label: 'nav.knowledge', icon: 'book' },
  { to: '/pipelines', label: 'nav.pipelines', icon: 'pipeline' },
]

// A sub page such as /work/42 keeps its section marked.
function isActive(to: string): boolean {
  const path = lp(to)
  return route.path === path || route.path.startsWith(`${path}/`)
}
</script>

<template>
  <div class="side" :class="{ collapsed: props.collapsed }">
    <div class="side-head">
      <RouterLink :to="lp('/inbox')" class="brand" :aria-label="t('shell.brandLink')" :title="t('shell.brandLink')">
        <LogoMark :size="26" />
        <span v-if="!props.collapsed" class="brand-name">Argus</span>
      </RouterLink>
      <button
        v-if="props.inDrawer"
        type="button"
        class="icon-btn"
        :aria-label="t('shell.closeNavigation')"
        :title="t('shell.closeNavigation')"
        data-test="drawer-close"
        @click="emit('closeDrawer')"
      >
        <AppIcon name="close" />
      </button>
      <button
        v-else
        type="button"
        class="icon-btn collapse"
        :aria-label="props.collapsed ? t('shell.expandSidebar') : t('shell.collapseSidebar')"
        :aria-pressed="props.collapsed"
        :title="props.collapsed ? t('shell.expandSidebar') : t('shell.collapseSidebar')"
        data-test="collapse"
        @click="emit('toggleCollapse')"
      >
        <AppIcon name="sidebar" />
      </button>
    </div>

    <nav class="side-nav" :aria-label="t('shell.mainNavigation')" data-test="main-nav">
      <ul>
        <li v-for="link in links" :key="link.to">
          <RouterLink
            :to="lp(link.to)"
            class="nav-link"
            :class="{ active: isActive(link.to) }"
            :aria-current="isActive(link.to) ? 'page' : undefined"
            :title="props.collapsed ? t(link.label) : undefined"
          >
            <AppIcon :name="link.icon" />
            <span :class="{ 'sr-only': props.collapsed }">{{ t(link.label) }}</span>
            <span
              v-if="link.to === '/inbox' && openCardCount"
              class="count num"
              :class="{ dot: props.collapsed }"
            >
              <span aria-hidden="true">{{ openCardCount }}</span>
              <span class="sr-only">, {{ tn('count.openCards', openCardCount) }}</span>
            </span>
            <span
              v-if="link.to === '/intake' && intakeNewCount"
              class="count num"
              :class="{ dot: props.collapsed }"
              data-test="intake-badge"
            >
              <span aria-hidden="true">{{ intakeNewCount }}</span>
              <span class="sr-only">, {{ tn('count.intakeNew', intakeNewCount) }}</span>
            </span>
          </RouterLink>
        </li>
      </ul>
    </nav>

    <div class="side-foot">
      <RouterLink
        :to="lp('/settings')"
        class="nav-link"
        :class="{ active: isActive('/settings') }"
        :aria-current="isActive('/settings') ? 'page' : undefined"
        :title="props.collapsed ? t('nav.settings') : undefined"
        data-test="settings-link"
      >
        <AppIcon name="settings" />
        <span :class="{ 'sr-only': props.collapsed }">{{ t('nav.settings') }}</span>
      </RouterLink>
      <AccountMenu :collapsed="props.collapsed" />
    </div>
  </div>
</template>

<style scoped>
.side {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--bg-side);
}

.side-head {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2);
  min-height: var(--bar-height);
  padding: 0 var(--s3) 0 var(--s4);
}

.brand {
  display: inline-flex;
  align-items: center;
  gap: var(--s3);
  padding: var(--s1);
  border-radius: var(--radius-sm);
  color: var(--text);
  font-weight: 700;
  font-size: 1.1rem;
  text-decoration: none;
}

.collapsed .side-head {
  flex-direction: column;
  justify-content: center;
  gap: var(--s1);
  padding: var(--s3) 0 var(--s1);
}

.side-nav {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--s3);
}

.side-nav ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: var(--s1);
}

.nav-link {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--s3);
  min-height: var(--target);
  padding: var(--s2) var(--s3);
  border-radius: var(--radius-sm);
  color: var(--muted);
  font-weight: 550;
  text-decoration: none;
}

.nav-link:hover {
  background: var(--surface-3);
  color: var(--text);
}

.nav-link.active {
  background: var(--accent-soft);
  color: var(--accent-soft-text);
}

.nav-link:focus-visible {
  outline-offset: -2px;
}

.collapsed .nav-link {
  justify-content: center;
  padding: var(--s2) 0;
}

.count {
  margin-left: auto;
  min-width: 22px;
  padding: 0 7px;
  border-radius: 999px;
  background: var(--accent);
  color: var(--on-accent);
  font-size: 0.76rem;
  font-weight: 700;
  line-height: 22px;
  text-align: center;
}

.count.dot {
  position: absolute;
  top: -2px;
  right: 2px;
  min-width: 16px;
  padding: 0 4px;
  font-size: 0.66rem;
  line-height: 16px;
}

.side-foot {
  flex: none;
  display: grid;
  gap: var(--s2);
  padding: var(--s3);
  border-top: 1px solid var(--border);
}
</style>
