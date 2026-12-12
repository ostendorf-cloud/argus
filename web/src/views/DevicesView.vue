<script setup lang="ts">
import { computed, nextTick, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { Device, EnrolmentToken, SigningKeyStatus } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import DeviceCard from '../components/DeviceCard.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { t } from '../i18n'
import { groupDevices, parseShowRevoked, toRevokedQuery } from '../lib/deviceFilter'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { enrolCommands } from '../lib/project'
import { reportError } from '../state'

const devices = ref<Device[] | null>(null)
const keyStates = ref<SigningKeyStatus[]>([])
const enrolment = ref<EnrolmentToken | null>(null)
const deviceName = ref('')
const copied = ref<'install' | 'manual' | null>(null)
const busy = ref(false)
const failed = ref(false)

async function load(): Promise<void> {
  try {
    devices.value = await api.devices()
    failed.value = false
  } catch (cause) {
    failed.value = true
    reportError(cause)
    return
  }
  // The state of the keys in the GitHub account is a hint. The page works without it.
  try {
    keyStates.value = (await api.signingKeys()).keys
  } catch {
    keyStates.value = []
  }
}

const refresh = usePolling(load)

function retry(): void {
  failed.value = false
  void load()
}

// The switch lives in the URL query, so a link and a reload keep it. Revoked devices are
// hidden by default.
const route = useRoute()
const router = useRouter()
const showRevoked = computed(() => parseShowRevoked(route.query))

function setShowRevoked(show: boolean): void {
  void router.replace({ query: toRevokedQuery(show) })
}

// A revoked device leaves the list. The line says where it went.
const revokedName = ref('')

const groups = computed(() => groupDevices(devices.value ?? []))
const shown = computed(() => (showRevoked.value ? devices.value ?? [] : groups.value.active))
// A machine of a revoked device still holds its enrolment, so the command must replace it.
const hasRevoked = computed(() => groups.value.revoked.length > 0)

// The server is the address this app was loaded from: the runner talks to the same one.
const commands = computed(() =>
  enrolCommands(window.location.origin, enrolment.value?.token ?? '', deviceName.value, hasRevoked.value),
)

// The button is disabled while the token is fetched, and the browser drops the focus of a
// disabled control. So the view keeps the opener and gives the focus back itself.
let opener: HTMLElement | null = null

function closeEnrolment(): void {
  enrolment.value = null
  const target = opener
  opener = null
  if (target?.isConnected) void nextTick(() => target.focus())
}

async function addDevice(): Promise<void> {
  opener = document.activeElement instanceof HTMLElement ? document.activeElement : null
  busy.value = true
  copied.value = null
  deviceName.value = ''
  try {
    enrolment.value = await api.enrolmentToken()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function copy(which: 'install' | 'manual'): Promise<void> {
  try {
    await navigator.clipboard.writeText(commands.value[which])
    copied.value = which
  } catch {
    reportError(new Error(t('device.copyFailed')))
  }
}
</script>

<template>
  <PageHeader :title="t('nav.devices')" :description="t('device.description')" width="wide">
    <template #actions>
      <button type="button" class="btn primary" :disabled="busy" data-test="add-device" @click="addDevice">
        <AppIcon name="plus" :size="18" />
        {{ t('device.add') }}
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <LoadFailed v-if="devices === null && failed" @retry="retry" />
    <SkeletonList v-else-if="devices === null" :rows="3" tall :label="t('device.loading')" />

    <template v-else>
      <p v-if="revokedName !== ''" class="card" role="status" data-test="revoked-notice">
        {{ t('device.revokedNotice', { name: revokedName }) }}
      </p>
      <label v-if="hasRevoked" class="check-label show-revoked">
        <input
          type="checkbox"
          :checked="showRevoked"
          data-test="show-revoked"
          @change="setShowRevoked(($event.target as HTMLInputElement).checked)"
        />
        {{ t('device.showRevoked', { count: groups.revoked.length }) }}
      </label>

      <EmptyState
        v-if="shown.length === 0"
        icon="devices"
        :title="hasRevoked ? t('device.noneActiveTitle') : t('device.emptyTitle')"
        :hint="hasRevoked ? t('device.noneActiveHint') : t('device.emptyHint')"
        data-test="empty"
      >
        <button type="button" class="btn primary" :disabled="busy" @click="addDevice">{{ t('device.add') }}</button>
      </EmptyState>

      <div v-else class="device-grid">
        <DeviceCard
          v-for="device in shown"
          :key="device.id"
          :device="device"
          :key-states="keyStates"
          @changed="refresh"
          @revoked="revokedName = $event"
        />
      </div>
    </template>
  </div>

  <ModalDialog :open="enrolment !== null" :label="t('device.add')" @close="closeEnrolment">
    <div v-if="enrolment" class="stack form">
      <p>{{ t('device.addIntro') }}</p>

      <div class="field">
        <label for="enrol-name">{{ t('device.nameLabel') }}</label>
        <input
          id="enrol-name"
          v-model="deviceName"
          type="text"
          maxlength="64"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          data-test="enrol-name"
        />
        <span class="hint">{{ t('device.nameOptionalHint') }}</span>
      </div>

      <section class="stack way" aria-labelledby="enrol-install">
        <h3 id="enrol-install">{{ t('device.installTitle') }}</h3>
        <p class="muted small">{{ t('device.installText') }}</p>
        <pre class="codeblock" tabindex="0" data-test="install-command">{{ commands.install }}</pre>
        <div class="row">
          <button type="button" class="btn small" @click="copy('install')">
            <AppIcon name="copy" :size="16" />
            {{ t('device.copy') }}
          </button>
          <span v-if="copied === 'install'" class="small" role="status">{{ t('device.copied') }}</span>
        </div>
      </section>

      <section class="stack way" aria-labelledby="enrol-manual">
        <h3 id="enrol-manual">{{ t('device.manualTitle') }}</h3>
        <p class="muted small">{{ t('device.manualText') }}</p>
        <pre class="codeblock" tabindex="0" data-test="manual-command">{{ commands.manual }}</pre>
        <div class="row">
          <button type="button" class="btn small" @click="copy('manual')">
            <AppIcon name="copy" :size="16" />
            {{ t('device.copy') }}
          </button>
          <span v-if="copied === 'manual'" class="small" role="status">{{ t('device.copied') }}</span>
        </div>
      </section>

      <p v-if="hasRevoked" class="muted small" data-test="force-note">{{ t('device.forceNote') }}</p>
      <p class="muted small">
        {{ t('device.tokenNote', { time: formatDateTime(enrolment.expires_at) }) }}
      </p>
      <div class="row form-actions">
        <button type="button" class="btn primary" @click="closeEnrolment">{{ t('action.done') }}</button>
      </div>
    </div>
  </ModalDialog>
</template>

<style scoped>
.device-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 400px), 1fr));
  gap: var(--s5);
  align-items: start;
}

.show-revoked {
  margin-bottom: var(--s4);
}

.way {
  gap: var(--s2);
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}
</style>
