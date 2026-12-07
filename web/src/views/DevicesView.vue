<script setup lang="ts">
import { ref } from 'vue'
import { api } from '../api/client'
import type { Device, EnrolmentToken } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { formatDateTime, formatRelative } from '../lib/format'
import { usePolling } from '../lib/poll'
import { deviceState } from '../lib/status'
import { reportError } from '../state'

const devices = ref<Device[] | null>(null)
const enrolment = ref<EnrolmentToken | null>(null)
const copied = ref(false)
const busy = ref(false)
// Slot numbers the owner typed but did not save yet, by device id.
const slotDrafts = ref<Record<string, number | ''>>({})

async function load(): Promise<void> {
  try {
    devices.value = await api.devices()
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)

function versions(device: Device): { name: string; value: string }[] {
  const inv = device.inventory
  return [
    { name: 'runner', value: inv.runner_version },
    { name: 'claude', value: inv.claude_version },
    { name: 'git', value: inv.git_version },
    { name: 'mise', value: inv.mise_version },
  ]
}

function platform(device: Device): string {
  const inv = device.inventory
  const parts = [inv.os, inv.arch].filter((part) => part !== '')
  if (inv.cpu_cores > 0) parts.push(`${inv.cpu_cores} cores`)
  return parts.join(', ') || 'unknown platform'
}

function slotValue(device: Device): number | '' {
  return slotDrafts.value[device.id] ?? device.slots
}

function slotChanged(device: Device): boolean {
  const draft = slotDrafts.value[device.id]
  return draft !== undefined && draft !== device.slots
}

function onSlotInput(device: Device, event: Event): void {
  const raw = (event.target as HTMLInputElement).value
  slotDrafts.value[device.id] = raw === '' ? '' : Number(raw)
}

async function saveSlots(device: Device): Promise<void> {
  const draft = slotDrafts.value[device.id]
  if (typeof draft !== 'number' || !Number.isInteger(draft) || draft < 0) {
    reportError(new Error('Slots is a whole number of zero or more.'))
    return
  }
  try {
    await api.patchDevice(device.id, { slots: draft })
    delete slotDrafts.value[device.id]
    await refresh()
  } catch (cause) {
    reportError(cause)
  }
}

async function revoke(device: Device): Promise<void> {
  if (!window.confirm(`Revoke "${device.name}"? The device can no longer take work. This cannot be undone here.`)) {
    return
  }
  try {
    await api.revokeDevice(device.id)
    await refresh()
  } catch (cause) {
    reportError(cause)
  }
}

async function addDevice(): Promise<void> {
  busy.value = true
  copied.value = false
  try {
    enrolment.value = await api.enrolmentToken()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

async function copyCommand(): Promise<void> {
  if (!enrolment.value) return
  try {
    await navigator.clipboard.writeText(enrolment.value.command)
    copied.value = true
  } catch {
    reportError(new Error('Copying failed. Select the command and copy it by hand.'))
  }
}
</script>

<template>
  <PageHeader title="Devices" description="The runners that execute the steps, with their slots and tool versions.">
    <template #actions>
      <button type="button" class="btn primary" :disabled="busy" data-test="add-device" @click="addDevice">
        <AppIcon name="plus" :size="18" />
        Add device
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <SkeletonList v-if="devices === null" :rows="3" label="Loading devices" />

    <EmptyState
      v-else-if="devices.length === 0"
      icon="devices"
      title="No device is registered"
      hint="Work runs on your own devices. Add one to get a command that enrols it."
    >
      <button type="button" class="btn primary" :disabled="busy" @click="addDevice">Add device</button>
    </EmptyState>

    <div v-else class="table-card">
      <table class="data">
        <thead>
          <tr>
            <th scope="col">Device</th>
            <th scope="col" class="fit">State</th>
            <th scope="col" class="fit">Busy</th>
            <th scope="col">Versions</th>
            <th scope="col" class="fit">Last seen</th>
            <th scope="col" class="fit">Slots</th>
            <th scope="col" class="fit"><span class="sr-only">Actions</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="device in devices" :key="device.id" :class="{ revoked: device.revoked }">
            <th scope="row">
              <span class="primary name">{{ device.name }}</span>
              <span class="sub">{{ platform(device) }}</span>
            </th>
            <td data-label="State">
              <span class="badge" :class="deviceState(device).tone">{{ deviceState(device).text }}</span>
            </td>
            <td data-label="Busy" class="num nowrap">{{ device.busy }} of {{ device.slots }}</td>
            <td data-label="Versions">
              <span class="versions">
                <span v-for="version in versions(device)" :key="version.name" class="nowrap">
                  {{ version.name }}
                  <span v-if="version.value" class="mono">{{ version.value }}</span>
                  <strong v-else class="missing">not found</strong>
                </span>
              </span>
            </td>
            <td data-label="Last seen" class="nowrap muted" :title="formatDateTime(device.last_seen_at)">
              {{ formatRelative(device.last_seen_at) }}
            </td>
            <td data-label="Slots">
              <span v-if="!device.revoked" class="row slot-edit">
                <input
                  class="slots"
                  type="number"
                  min="0"
                  step="1"
                  inputmode="numeric"
                  :aria-label="`Slots of ${device.name}`"
                  :value="slotValue(device)"
                  @input="onSlotInput(device, $event)"
                  @keydown.enter.prevent="saveSlots(device)"
                />
                <button type="button" class="btn small" :disabled="!slotChanged(device)" @click="saveSlots(device)">
                  Save
                </button>
              </span>
              <span v-else class="muted num">{{ device.slots }}</span>
            </td>
            <td class="right nowrap">
              <button v-if="!device.revoked" type="button" class="btn small danger" @click="revoke(device)">
                Revoke
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </div>
  </div>

  <ModalDialog :open="enrolment !== null" label="Add device" @close="enrolment = null">
    <div v-if="enrolment" class="stack">
      <p>Run this command on the new device. It registers the device with this server.</p>
      <pre class="codeblock" tabindex="0">{{ enrolment.command }}</pre>
      <div class="row">
        <button type="button" class="btn primary" @click="copyCommand">Copy command</button>
        <span v-if="copied" class="small" role="status">Copied.</span>
      </div>
      <p class="muted small">
        The command is shown only once. Its token is valid until {{ formatDateTime(enrolment.expires_at) }}.
      </p>
      <div><button type="button" class="btn" @click="enrolment = null">Done</button></div>
    </div>
  </ModalDialog>
</template>

<style scoped>
.revoked .name {
  color: var(--muted);
  text-decoration: line-through;
}

.versions {
  display: flex;
  flex-wrap: wrap;
  gap: 0 12px;
  font-size: 0.87rem;
}

.slot-edit {
  flex-wrap: nowrap;
  gap: 6px;
}

.slots {
  width: 68px;
  min-height: 30px;
  padding: 3px 8px;
}

.missing {
  color: var(--bad-text);
}
</style>
