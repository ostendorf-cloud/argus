<script setup lang="ts">
import { ref } from 'vue'
import { api } from '../api/client'
import type { Device, EnrolmentToken } from '../api/types'
import { formatDateTime, formatRelative } from '../lib/format'
import { usePolling } from '../lib/poll'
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
  <div class="page">
    <div class="page-head">
      <h1>Devices</h1>
      <button type="button" class="btn primary" :disabled="busy" @click="addDevice">Add device</button>
    </div>

    <section v-if="enrolment" class="card stack" aria-labelledby="enrol-heading">
      <h2 id="enrol-heading">Run this on the new device</h2>
      <p class="small">
        The command is shown only once. Its token is valid until
        {{ formatDateTime(enrolment.expires_at) }}.
      </p>
      <pre class="codeblock" tabindex="0">{{ enrolment.command }}</pre>
      <div class="row">
        <button type="button" class="btn" @click="copyCommand">Copy command</button>
        <span v-if="copied" class="small" role="status">Copied.</span>
        <button type="button" class="btn" @click="enrolment = null">Done, hide it</button>
      </div>
    </section>

    <p v-if="devices === null" class="card empty" role="status">Loading devices.</p>
    <p v-else-if="devices.length === 0" class="card empty">
      No device is registered. Add one to run work.
    </p>

    <ul v-else class="rows">
      <li v-for="device in devices" :key="device.id" :class="{ revoked: device.revoked }">
        <div class="row spread">
          <span class="title">{{ device.name }}</span>
          <span class="row">
            <span v-if="device.revoked" class="badge bad">Revoked</span>
            <span v-else class="badge" :class="device.online ? 'good' : 'neutral'">
              {{ device.online ? 'Online' : 'Offline' }}
            </span>
          </span>
        </div>
        <div class="meta">
          <span class="num">{{ device.busy }} of {{ device.slots }} slots busy</span>
          <span :title="formatDateTime(device.last_seen_at)">last seen {{ formatRelative(device.last_seen_at) }}</span>
          <span>{{ platform(device) }}</span>
        </div>
        <div class="meta">
          <span v-for="version in versions(device)" :key="version.name">
            {{ version.name }}
            <span v-if="version.value" class="mono">{{ version.value }}</span>
            <strong v-else class="missing">not found</strong>
          </span>
        </div>
        <div v-if="!device.revoked" class="row controls">
          <label :for="`slots-${device.id}`" class="small">Slots</label>
          <input
            :id="`slots-${device.id}`"
            class="slots"
            type="number"
            min="0"
            step="1"
            inputmode="numeric"
            :value="slotValue(device)"
            @input="onSlotInput(device, $event)"
            @keydown.enter.prevent="saveSlots(device)"
          />
          <button type="button" class="btn small" :disabled="!slotChanged(device)" @click="saveSlots(device)">
            Save slots
          </button>
          <button type="button" class="btn small danger" @click="revoke(device)">Revoke</button>
        </div>
      </li>
    </ul>
  </div>
</template>

<style scoped>
.revoked .title {
  color: var(--muted);
  text-decoration: line-through;
}

.slots {
  width: 76px;
  min-height: 30px;
  padding: 3px 8px;
}

.controls {
  margin-top: 2px;
}

.missing {
  color: var(--bad-text);
}
</style>
