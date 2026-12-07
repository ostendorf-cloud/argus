<script setup lang="ts">
import { computed, ref } from 'vue'
import { api } from '../api/client'
import type { Device, EnrolmentToken } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import DeviceCard from '../components/DeviceCard.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { t } from '../i18n'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { enrolCommands } from '../lib/project'
import { reportError } from '../state'

const devices = ref<Device[] | null>(null)
const enrolment = ref<EnrolmentToken | null>(null)
const deviceName = ref('')
const copied = ref<'install' | 'manual' | null>(null)
const busy = ref(false)

async function load(): Promise<void> {
  try {
    devices.value = await api.devices()
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)

// The server is the address this app was loaded from: the runner talks to the same one.
const commands = computed(() =>
  enrolCommands(window.location.origin, enrolment.value?.token ?? '', deviceName.value),
)

async function addDevice(): Promise<void> {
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
    <SkeletonList v-if="devices === null" :rows="3" tall :label="t('device.loading')" />

    <EmptyState
      v-else-if="devices.length === 0"
      icon="devices"
      :title="t('device.emptyTitle')"
      :hint="t('device.emptyHint')"
    >
      <button type="button" class="btn primary" :disabled="busy" @click="addDevice">{{ t('device.add') }}</button>
    </EmptyState>

    <div v-else class="device-grid">
      <DeviceCard v-for="device in devices" :key="device.id" :device="device" @changed="refresh" />
    </div>
  </div>

  <ModalDialog :open="enrolment !== null" :label="t('device.add')" @close="enrolment = null">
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

      <p class="muted small">
        {{ t('device.tokenNote', { time: formatDateTime(enrolment.expires_at) }) }}
      </p>
      <div class="row form-actions">
        <button type="button" class="btn primary" @click="enrolment = null">{{ t('action.done') }}</button>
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

.way {
  gap: var(--s2);
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}
</style>
