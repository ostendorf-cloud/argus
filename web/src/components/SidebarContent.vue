<script setup lang="ts">
// What the sidebar shows. The shell puts it into the fixed sidebar on a wide screen and
// into the drawer on a narrow one.
import { useRoute } from 'vue-router'
import { openCardCount } from '../state'
import AccountMenu from './AccountMenu.vue'
import AppIcon, { type IconName } from './AppIcon.vue'
import LogoMark from './LogoMark.vue'

const props = defineProps<{ collapsed: boolean; inDrawer: boolean }>()
const emit = defineEmits<{ toggleCollapse: []; closeDrawer: [] }>()

const route = useRoute()

const links: { to: string; label: string; icon: IconName }[] = [
  { to: '/inbox', label: 'Inbox', icon: 'inbox' },
  { to: '/work', label: 'Work', icon: 'work' },
  { to: '/repositories', label: 'Repositories', icon: 'repositories' },
  { to: '/devices', label: 'Devices', icon: 'devices' },
  { to: '/usage', label: 'Usage', icon: 'usage' },
  { to: '/decisions', label: 'Decisions', icon: 'decisions' },
]

// A sub page such as /work/42 keeps its section marked.
function isActive(to: string): boolean {
  return route.path === to || route.path.startsWith(`${to}/`)
}

function countLabel(count: number): string {
  return `${count} open ${count === 1 ? 'card' : 'cards'}`
}
</script>

<template>
  <div class="side" :class="{ collapsed: props.collapsed }">
    <div class="side-head">
      <RouterLink to="/inbox" class="brand" aria-label="Argus, go to the inbox">
        <LogoMark :size="24" />
        <span v-if="!props.collapsed" class="brand-name">Argus</span>
      </RouterLink>
      <button
        v-if="props.inDrawer"
        type="button"
        class="icon-btn"
        aria-label="Close navigation"
        data-test="drawer-close"
        @click="emit('closeDrawer')"
      >
        <AppIcon name="close" />
      </button>
      <button
        v-else
        type="button"
        class="icon-btn collapse"
        :aria-label="props.collapsed ? 'Expand sidebar' : 'Collapse sidebar'"
        :aria-pressed="props.collapsed"
        :title="props.collapsed ? 'Expand sidebar' : 'Collapse sidebar'"
        data-test="collapse"
        @click="emit('toggleCollapse')"
      >
        <AppIcon name="sidebar" />
      </button>
    </div>

    <nav class="side-nav" aria-label="Main">
      <ul>
        <li v-for="link in links" :key="link.to">
          <RouterLink
            :to="link.to"
            class="nav-link"
            :class="{ active: isActive(link.to) }"
            :aria-current="isActive(link.to) ? 'page' : undefined"
            :title="props.collapsed ? link.label : undefined"
          >
            <AppIcon :name="link.icon" />
            <span :class="{ 'sr-only': props.collapsed }">{{ link.label }}</span>
            <span
              v-if="link.to === '/inbox' && openCardCount"
              class="count num"
              :class="{ dot: props.collapsed }"
            >
              <span aria-hidden="true">{{ openCardCount }}</span>
              <span class="sr-only">, {{ countLabel(openCardCount) }}</span>
            </span>
          </RouterLink>
        </li>
      </ul>
    </nav>

    <div class="side-foot">
      <RouterLink
        to="/settings"
        class="nav-link"
        :class="{ active: isActive('/settings') }"
        :aria-current="isActive('/settings') ? 'page' : undefined"
        :title="props.collapsed ? 'Settings' : undefined"
      >
        <AppIcon name="settings" />
        <span :class="{ 'sr-only': props.collapsed }">Settings</span>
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
  gap: 8px;
  min-height: var(--bar-height);
  padding: 0 10px 0 14px;
}

.brand {
  display: inline-flex;
  align-items: center;
  gap: 9px;
  padding: 4px;
  border-radius: var(--radius-sm);
  color: var(--text);
  font-weight: 700;
  font-size: 1.02rem;
  text-decoration: none;
}

.collapsed .side-head {
  flex-direction: column;
  justify-content: center;
  gap: 2px;
  padding: 10px 0 2px;
}

.side-nav {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: 6px 10px;
}

.side-nav ul {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 2px;
}

.nav-link {
  position: relative;
  display: flex;
  align-items: center;
  gap: 10px;
  min-height: 36px;
  padding: 6px 10px;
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
  padding: 6px 0;
}

.count {
  margin-left: auto;
  min-width: 20px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--accent);
  color: var(--on-accent);
  font-size: 0.74rem;
  font-weight: 700;
  line-height: 20px;
  text-align: center;
}

.count.dot {
  position: absolute;
  top: -3px;
  right: 0;
  min-width: 16px;
  padding: 0 4px;
  font-size: 0.66rem;
  line-height: 16px;
}

.side-foot {
  flex: none;
  display: grid;
  gap: 6px;
  padding: 8px 10px 10px;
  border-top: 1px solid var(--border);
}
</style>
