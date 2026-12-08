<script setup lang="ts">
// The account block at the foot of the sidebar. It opens a small panel with the
// notification control, the theme, the language and the logout.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import { lp, t } from '../i18n'
import { initials } from '../lib/format'
import { me, reportError, resetSession } from '../state'
import AppIcon from './AppIcon.vue'
import LanguageChoice from './LanguageChoice.vue'
import PushToggle from './PushToggle.vue'
import ThemeChoice from './ThemeChoice.vue'

const props = defineProps<{ collapsed: boolean }>()

const router = useRouter()
const route = useRoute()
const open = ref(false)
const root = ref<HTMLElement | null>(null)
const trigger = ref<HTMLButtonElement | null>(null)
const panel = ref<HTMLElement | null>(null)

const name = computed(() => me.value?.name || me.value?.subject || t('account.fallbackName'))
// How the user signed in, under the name.
const email = computed(() => {
  if (me.value?.kind === 'github') return t('profile.wayGitHub')
  return me.value?.kind === 'oidc' ? t('profile.wayOidc') : me.value ? t('profile.wayOwner') : ''
})
const avatar = computed(() => initials(me.value?.name || me.value?.subject || ''))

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
// A change of the language keeps the page and keeps the panel open.
watch(
  () => `${String(route.name)}|${String(route.params.id ?? '')}`,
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
  await router.replace(lp('/login'))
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
      :aria-label="t('account.label')"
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
        <h3 id="account-notifications">{{ t('settings.notifications') }}</h3>
        <PushToggle />
      </section>

      <section class="block" aria-labelledby="account-theme">
        <h3 id="account-theme">{{ t('theme.label') }}</h3>
        <ThemeChoice />
      </section>

      <section class="block" aria-labelledby="account-language">
        <h3 id="account-language">{{ t('language.label') }}</h3>
        <LanguageChoice />
      </section>

      <div class="block actions">
        <RouterLink class="btn ghost item" :to="lp('/profile')" data-test="account-profile">
          <AppIcon name="user" :size="18" />
          {{ t('account.profile') }}
        </RouterLink>
        <RouterLink class="btn ghost item" :to="lp('/settings')">
          <AppIcon name="settings" :size="18" />
          {{ t('nav.settings') }}
        </RouterLink>
        <button type="button" class="btn ghost item" data-test="logout" @click="logout">
          <AppIcon name="logout" :size="18" />
          {{ t('account.logout') }}
        </button>
      </div>
    </div>

    <button
      ref="trigger"
      type="button"
      class="account-trigger"
      aria-controls="account-panel"
      :aria-expanded="open"
      :aria-label="t('account.trigger', { name })"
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
  gap: var(--s3);
  width: 100%;
  min-height: var(--target);
  padding: var(--s2);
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
  padding: var(--s2) 0;
}

.avatar {
  flex: none;
  display: grid;
  place-items: center;
  width: 34px;
  height: 34px;
  border-radius: 50%;
  background: var(--accent-soft);
  color: var(--accent-soft-text);
  font-size: 0.78rem;
  font-weight: 700;
  letter-spacing: 0.02em;
}

.who-text {
  display: grid;
  min-width: 0;
  flex: 1;
  line-height: 1.3;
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
  bottom: calc(100% + var(--s2));
  z-index: 40;
  /* As wide as the sidebar allows, and never narrower than its content needs. */
  width: 100%;
  min-width: 280px;
  max-width: calc(100vw - 24px);
  max-height: calc(100dvh - 96px);
  overflow-y: auto;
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
  gap: var(--s3);
  padding: var(--s4);
}

.block {
  display: grid;
  gap: var(--s2);
  padding: var(--s4);
  border-top: 1px solid var(--border);
}

/* The panel is narrow: the choices show their words and leave the icons out. */
.block :deep(.segmented .icon) {
  display: none;
}

.block h3 {
  font-size: 0.8rem;
  color: var(--muted);
  font-weight: 600;
}

.actions {
  gap: 2px;
  padding: var(--s2);
}

.item {
  justify-content: flex-start;
  gap: var(--s3);
  width: 100%;
  font-weight: 500;
}
</style>
