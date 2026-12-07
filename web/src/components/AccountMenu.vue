<script setup lang="ts">
// The account block at the foot of the sidebar. It opens a small panel with the
// notification control, the theme and the logout.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { initials } from '../lib/format'
import { me, reportError, resetSession } from '../state'
import AppIcon from './AppIcon.vue'
import PushToggle from './PushToggle.vue'
import ThemeChoice from './ThemeChoice.vue'

const props = defineProps<{ collapsed: boolean }>()

const router = useRouter()
const route = useRoute()
const open = ref(false)
const root = ref<HTMLElement | null>(null)
const trigger = ref<HTMLButtonElement | null>(null)
const panel = ref<HTMLElement | null>(null)

const name = computed(() => me.value?.name || me.value?.subject || 'Account')
const email = computed(() => me.value?.email ?? '')
const avatar = computed(() => initials(me.value?.name ?? '', email.value))

async function toggle(): Promise<void> {
  open.value = !open.value
  if (!open.value) return
  await nextTick()
  panel.value?.focus()
}

function close(returnFocus: boolean): void {
  if (!open.value) return
  open.value = false
  if (returnFocus) trigger.value?.focus()
}

// Escape closes only this panel, not a drawer around it.
function onKeydown(event: KeyboardEvent): void {
  if (event.key !== 'Escape' || !open.value) return
  event.preventDefault()
  event.stopPropagation()
  close(true)
}

function onPointerDown(event: Event): void {
  if (open.value && root.value && !root.value.contains(event.target as Node)) close(false)
}

onMounted(() => document.addEventListener('pointerdown', onPointerDown))
onBeforeUnmount(() => document.removeEventListener('pointerdown', onPointerDown))
watch(
  () => route.fullPath,
  () => close(false),
)

async function logout(): Promise<void> {
  try {
    await api.logout()
  } catch (cause) {
    reportError(cause)
    return
  }
  open.value = false
  resetSession()
  await router.replace({ name: 'login' })
}
</script>

<template>
  <div ref="root" class="account" :class="{ collapsed: props.collapsed }" @keydown="onKeydown">
    <div
      v-if="open"
      id="account-panel"
      ref="panel"
      class="account-panel"
      role="group"
      aria-label="Account"
      tabindex="-1"
    >
      <div class="who">
        <span class="avatar" aria-hidden="true">{{ avatar }}</span>
        <span class="who-text">
          <strong>{{ name }}</strong>
          <span v-if="email" class="muted small">{{ email }}</span>
        </span>
      </div>

      <section class="block" aria-labelledby="account-notifications">
        <h3 id="account-notifications">Notifications</h3>
        <PushToggle />
      </section>

      <section class="block" aria-labelledby="account-theme">
        <h3 id="account-theme">Theme</h3>
        <ThemeChoice />
      </section>

      <div class="block actions">
        <RouterLink class="btn ghost item" to="/settings">
          <AppIcon name="settings" :size="18" />
          Settings
        </RouterLink>
        <button type="button" class="btn ghost item" data-test="logout" @click="logout">
          <AppIcon name="logout" :size="18" />
          Log out
        </button>
      </div>
    </div>

    <button
      ref="trigger"
      type="button"
      class="account-trigger"
      aria-controls="account-panel"
      :aria-expanded="open"
      :aria-label="`Account: ${name}`"
      :title="props.collapsed ? name : undefined"
      @click="toggle"
    >
      <span class="avatar" aria-hidden="true">{{ avatar }}</span>
      <span v-if="!props.collapsed" class="who-text">
        <strong>{{ name }}</strong>
        <span v-if="email" class="muted small">{{ email }}</span>
      </span>
      <AppIcon v-if="!props.collapsed" name="chevrons" :size="16" />
    </button>
  </div>
</template>

<style scoped>
.account {
  position: relative;
}

.account-trigger {
  display: flex;
  align-items: center;
  gap: 10px;
  width: 100%;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--radius-sm);
  background: transparent;
  text-align: left;
  cursor: pointer;
  color: var(--muted);
}

.account-trigger:hover,
.account-trigger[aria-expanded='true'] {
  background: var(--surface-3);
}

.collapsed .account-trigger {
  justify-content: center;
  padding: 6px 0;
}

.avatar {
  flex: none;
  display: grid;
  place-items: center;
  width: 30px;
  height: 30px;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent-soft-text);
  font-size: 0.75rem;
  font-weight: 700;
  letter-spacing: 0.02em;
}

.who-text {
  display: grid;
  min-width: 0;
  flex: 1;
  line-height: 1.25;
  color: var(--text);
}

.who-text > * {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.account-panel {
  position: absolute;
  left: 0;
  bottom: calc(100% + 8px);
  z-index: 40;
  /* As wide as the sidebar allows, and never narrower than its content needs. */
  width: 100%;
  min-width: 264px;
  max-width: calc(100vw - 24px);
  background: var(--surface);
  border: 1px solid var(--border);
  border-radius: var(--radius);
  box-shadow: var(--shadow-lg);
}

.account-panel:focus-visible {
  outline-offset: 0;
}

.who {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 12px;
}

.block {
  display: grid;
  gap: 8px;
  padding: 12px;
  border-top: 1px solid var(--border);
}

.block h3 {
  font-size: 0.78rem;
  color: var(--muted);
  font-weight: 600;
}

.actions {
  gap: 2px;
  padding: 6px;
}

.item {
  justify-content: flex-start;
  gap: 10px;
  width: 100%;
  font-weight: 500;
}
</style>
