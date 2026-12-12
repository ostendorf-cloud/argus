<script setup lang="ts">
// One device as a card: who it is, what it does right now and what it has installed.
import { computed, nextTick, ref } from 'vue'
import { api, ApiError } from '../api/client'
import type { Device, SigningKeyStatus } from '../api/types'
import { t, tn, type MessageKey } from '../i18n'
import { confirmation } from '../lib/confirm'
import { formatDate, formatDateTime, formatRelative } from '../lib/format'
import { deviceChecks, deviceState, requirementsMissing, signingFailed } from '../lib/status'
import { reportError } from '../state'
import AppIcon from './AppIcon.vue'
import RateLimitList from './RateLimitList.vue'

const props = defineProps<{
  device: Device
  /** The state of the keys in the GitHub account, when the user signed in with GitHub. */
  keyStates?: SigningKeyStatus[]
}>()
const emit = defineEmits<{ changed: []; revoked: [name: string] }>()

const state = computed(() => deviceState(props.device))
const checks = computed(() => deviceChecks(props.device))
const missing = computed(() => !props.device.revoked && requirementsMissing(props.device))

// A device whose protocol does not fit gets no work. The card says why and what to update.
const protocol = computed(() => props.device.protocol)
const updateNeeded = computed(() => !props.device.revoked && protocol.value.state !== 'ok')
const updateText = computed(() =>
  protocol.value.state === 'server_too_old' ? t('device.updateServer') : t('device.updateRunner'),
)
const runnerProtocol = computed(() =>
  t('device.protocolRunner', {
    protocol: protocol.value.runner > 0 ? String(protocol.value.runner) : t('device.protocolNone'),
    version: props.device.inventory.runner_version || t('device.versionUnknown'),
  }),
)
const serverProtocol = computed(() =>
  t('device.protocolServer', {
    min: String(protocol.value.min_runner),
    max: String(protocol.value.server),
    version: protocol.value.server_version || t('device.versionUnknown'),
  }),
)

const platform = computed(() => {
  const inventory = props.device.inventory
  const parts = [inventory.os, inventory.arch].filter((part) => part !== '')
  if (inventory.cpu_cores > 0) parts.push(tn('count.cores', inventory.cpu_cores))
  return parts.join(', ') || t('device.platformUnknown')
})

// ---- signing keys ----
interface KeyRow {
  key: string
  fingerprint: string
  profiles: string[]
}

// The server lists the keys with their profiles. A reply without the list (an older server)
// falls back to what the runner reported.
const keyRows = computed<KeyRow[]>(() => {
  if (props.device.keys && props.device.keys.length > 0) return props.device.keys
  const inventory = props.device.inventory
  const lines = inventory.signing_keys && inventory.signing_keys.length > 0 ? inventory.signing_keys : [inventory.signing_key ?? '']
  return lines.map((line) => line.trim()).filter((line) => line !== '').map((key) => ({ key, fingerprint: '', profiles: [] }))
})
const signingOpen = computed(() => signingFailed(props.device))
const keyCopied = ref<string | null>(null)
const registering = ref<string | null>(null)

/** The key without its comment: what the server compares. */
function bare(key: string): string {
  return key.split(/\s+/).slice(0, 2).join(' ')
}

function stateOf(key: string): SigningKeyStatus | undefined {
  return props.keyStates?.find((entry) => entry.key === bare(key))
}

const stateKeys: Record<string, MessageKey> = {
  registered: 'device.keyRegistered',
  not_registered: 'device.keyNotRegistered',
  unavailable: 'device.keyUnavailable',
  unknown: 'device.keyUnknown',
}

async function copyKey(key: string): Promise<void> {
  try {
    await navigator.clipboard.writeText(key)
    keyCopied.value = key
  } catch {
    reportError(new Error(t('device.signingCopyFailed')))
  }
}

// The click is the owner's confirmation: nothing is added to the account without it.
async function registerKey(key: string): Promise<void> {
  if (registering.value !== null) return
  registering.value = key
  try {
    await api.registerSigningKey({ key: bare(key), device_id: props.device.id })
    emit('changed')
  } catch (cause) {
    reportError(cause)
  } finally {
    registering.value = null
  }
}

// ---- rename ----
const renaming = ref(false)
const nameDraft = ref('')
const nameProblem = ref('')
const nameBusy = ref(false)
const nameInput = ref<HTMLInputElement | null>(null)
const renameButton = ref<HTMLButtonElement | null>(null)

async function startRename(): Promise<void> {
  nameDraft.value = props.device.name
  nameProblem.value = ''
  renaming.value = true
  await nextTick()
  nameInput.value?.select()
}

async function stopRename(): Promise<void> {
  renaming.value = false
  nameProblem.value = ''
  await nextTick()
  renameButton.value?.focus()
}

async function saveName(): Promise<void> {
  const name = nameDraft.value.trim()
  if (name === props.device.name) {
    await stopRename()
    return
  }
  if (name.length < 1 || name.length > 64) {
    nameProblem.value = t('device.nameLength')
    return
  }
  nameBusy.value = true
  nameProblem.value = ''
  try {
    await api.patchDevice(props.device.id, { name })
    emit('changed')
    await stopRename()
  } catch (cause) {
    // A taken name is an answer to this field, not a failure of the app.
    if (cause instanceof ApiError && cause.status === 409) nameProblem.value = t('device.nameTaken', { name })
    else reportError(cause)
  } finally {
    nameBusy.value = false
  }
}

// ---- slots ----
const slotDraft = ref<number | ''>(props.device.slots)
const slotDirty = ref(false)
const slotValue = computed(() => (slotDirty.value ? slotDraft.value : props.device.slots))

function onSlotInput(event: Event): void {
  const raw = (event.target as HTMLInputElement).value
  slotDraft.value = raw === '' ? '' : Number(raw)
  slotDirty.value = slotDraft.value !== props.device.slots
}

async function saveSlots(): Promise<void> {
  const draft = slotDraft.value
  if (typeof draft !== 'number' || !Number.isInteger(draft) || draft < 0) {
    reportError(new Error(t('device.slotsInvalid')))
    return
  }
  try {
    await api.patchDevice(props.device.id, { slots: draft })
    slotDirty.value = false
    emit('changed')
  } catch (cause) {
    reportError(cause)
  }
}

async function revoke(): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.deviceRevoke.title', { name: props.device.name }),
    message: t('confirm.deviceRevoke.text'),
    confirmLabel: t('confirm.deviceRevoke.action'),
    destructive: true,
  })
  if (!sure) return
  try {
    await api.revokeDevice(props.device.id)
    emit('revoked', props.device.name)
    emit('changed')
  } catch (cause) {
    reportError(cause)
  }
}

const revokedText = computed(() =>
  props.device.revoked_at
    ? t('device.revokedOn', { date: formatDate(props.device.revoked_at) })
    : t('device.revokedOnUnknown'),
)

async function remove(): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.deviceRemove.title', { name: props.device.name }),
    message: t('confirm.deviceRemove.text'),
    confirmLabel: t('confirm.deviceRemove.action'),
    destructive: true,
  })
  if (!sure) return
  try {
    await api.removeDevice(props.device.id)
    emit('changed')
  } catch (cause) {
    reportError(cause)
  }
}
</script>

<template>
  <article
    class="card device"
    :class="{ revoked: device.revoked, warning: missing || updateNeeded }"
    :aria-labelledby="`device-${device.id}`"
    :data-device="device.id"
  >
    <header class="head">
      <form v-if="renaming" class="rename" @submit.prevent="saveName" @keydown.esc.prevent.stop="stopRename">
        <label class="sr-only" :for="`device-name-${device.id}`">{{ t('device.nameLabel') }}</label>
        <input
          :id="`device-name-${device.id}`"
          ref="nameInput"
          v-model="nameDraft"
          type="text"
          maxlength="64"
          autocomplete="off"
          autocapitalize="off"
          spellcheck="false"
          :disabled="nameBusy"
          :aria-invalid="nameProblem !== ''"
          :aria-describedby="nameProblem !== '' ? `device-name-error-${device.id}` : undefined"
          data-test="name-input"
        />
        <button type="submit" class="btn small primary" :disabled="nameBusy" data-test="name-save">
          {{ t('action.save') }}
        </button>
        <button type="button" class="btn small" :disabled="nameBusy" @click="stopRename">
          {{ t('action.cancel') }}
        </button>
        <p
          v-if="nameProblem !== ''"
          :id="`device-name-error-${device.id}`"
          class="form-error name-error"
          role="alert"
          data-test="name-error"
        >
          {{ nameProblem }}
        </p>
      </form>
      <template v-else>
        <div class="title">
          <h2 :id="`device-${device.id}`">{{ device.name }}</h2>
          <button
            v-if="!device.revoked"
            ref="renameButton"
            type="button"
            class="icon-btn"
            :aria-label="t('device.rename', { name: device.name })"
            :title="t('device.renameShort')"
            data-test="rename"
            @click="startRename"
          >
            <AppIcon name="edit" :size="18" />
          </button>
        </div>
        <div class="badges">
          <span v-if="updateNeeded" class="badge warn" data-test="update-needed">
            {{ t('device.updateNeeded') }}
          </span>
          <span v-if="missing" class="badge warn" data-test="requirements-missing">
            {{ t('device.requirementsMissing') }}
          </span>
          <span class="badge" :class="state.tone" data-test="state">{{ state.text }}</span>
        </div>
      </template>
    </header>

    <div v-if="updateNeeded" class="notice update" data-test="update-notice">
      <AppIcon name="alert" :size="18" />
      <div>
        <p>{{ updateText }}</p>
        <p class="small" data-test="update-runner">{{ runnerProtocol }}</p>
        <p class="small" data-test="update-server">{{ serverProtocol }}</p>
      </div>
    </div>

    <p v-if="missing" class="notice" data-test="requirements-notice">
      <AppIcon name="alert" :size="18" />
      <span>{{ t('device.requirementsNotice') }}</span>
    </p>

    <p v-if="device.revoked" class="muted revoked-note" data-test="revoked-on">{{ revokedText }}</p>

    <dl class="facts">
      <div>
        <dt>{{ t('device.busy') }}</dt>
        <dd class="num">{{ t('device.busyOf', { busy: device.busy, slots: device.slots }) }}</dd>
      </div>
      <div>
        <dt>{{ t('device.lastSeen') }}</dt>
        <dd :title="formatDateTime(device.last_seen_at)">{{ formatRelative(device.last_seen_at) }}</dd>
      </div>
      <div>
        <dt>{{ t('device.system') }}</dt>
        <dd>{{ platform }}</dd>
      </div>
      <div>
        <dt>{{ t('device.runner') }}</dt>
        <dd class="mono">{{ device.inventory.runner_version || t('device.versionUnknown') }}</dd>
      </div>
    </dl>

    <section
      v-if="!device.revoked && device.rate_limits.length > 0"
      class="checks"
      :aria-labelledby="`device-limits-${device.id}`"
      data-test="limits"
    >
      <h3 :id="`device-limits-${device.id}`">{{ t('limit.heading') }}</h3>
      <div>
        <RateLimitList :limits="device.rate_limits" hide-device />
      </div>
    </section>

    <section class="checks" :aria-labelledby="`device-checks-${device.id}`">
      <h3 :id="`device-checks-${device.id}`">{{ t('device.requirements') }}</h3>
      <p v-if="checks.legacy" class="muted small" data-test="legacy-note">{{ t('device.legacyNote') }}</p>
      <ul>
        <li
          v-for="check in checks.rows"
          :key="check.id"
          :class="{ failed: !check.ok && check.required, absent: !check.ok && !check.required }"
          :data-check="check.id"
        >
          <span class="mark" :class="check.ok ? 'ok' : check.required ? 'bad' : 'off'">
            <AppIcon :name="check.ok ? 'check' : check.required ? 'close' : 'minus'" :size="16" />
          </span>
          <span class="check-text">
            <span class="check-line">
              <strong>{{ check.label }}</strong>
              <span v-if="check.version" class="mono muted">{{ check.version }}</span>
              <span v-if="!check.required" class="tag">{{ t('device.optional') }}</span>
              <span class="check-state" :class="{ 'sr-only': check.ok }">
                {{ check.ok ? t('device.checkOk') : t('device.checkMissing') }}
              </span>
            </span>
            <!-- The detail is an English sentence of the runner and stays as it came. -->
            <span v-if="!check.ok && check.detail" class="detail" lang="en">{{ check.detail }}</span>
          </span>
        </li>
      </ul>
    </section>

    <!-- Closed by default, so the card stays calm. Open when the signing check failed. -->
    <details v-if="keyRows.length > 0" class="signing" :open="signingOpen" data-test="signing">
      <summary>{{ keyRows.length > 1 ? t('device.signingKeys', { count: keyRows.length }) : t('device.signingKey') }}</summary>
      <div class="signing-body">
        <div v-for="row in keyRows" :key="row.key" class="key-row stack" data-test="signing-key-row">
          <pre class="codeblock key" tabindex="0" data-test="signing-key">{{ row.key }}</pre>
          <p v-if="row.fingerprint" class="small mono" data-test="signing-fingerprint">{{ row.fingerprint }}</p>
          <p class="small" data-test="signing-profiles">
            {{ row.profiles.length > 0 ? t('device.keyProfiles', { profiles: row.profiles.join(', ') }) : t('device.keyNoProfile') }}
          </p>
          <p v-if="stateOf(row.key)" class="small" data-test="signing-state">
            <span class="badge" :class="stateOf(row.key)?.state === 'registered' ? 'good' : 'neutral'">
              {{ t(stateKeys[stateOf(row.key)?.state ?? 'unknown'] ?? 'device.keyUnknown') }}
            </span>
          </p>
          <div class="row">
            <button type="button" class="btn small" data-test="signing-copy" @click="copyKey(row.key)">
              <AppIcon name="copy" :size="16" />
              {{ t('device.signingCopy') }}
            </button>
            <button
              v-if="stateOf(row.key)?.can_register"
              type="button"
              class="btn small primary"
              :disabled="registering !== null"
              data-test="signing-register"
              @click="registerKey(row.key)"
            >
              {{ t('device.keyRegisterButton') }}
            </button>
            <span v-if="keyCopied === row.key" class="small" role="status">{{ t('device.copied') }}</span>
          </div>
        </div>
        <p class="muted small">{{ keyRows.length > 1 ? t('device.signingUseMany') : t('device.signingUse') }}</p>
        <p class="muted small">{{ t('device.signingRegister') }}</p>
        <p class="muted small">{{ t('device.signingWithout') }}</p>
      </div>
    </details>

    <footer v-if="device.revoked" class="foot">
      <button
        type="button"
        class="btn small danger"
        :aria-label="t('device.removeLabel', { name: device.name })"
        data-test="remove"
        @click="remove"
      >
        {{ t('device.remove') }}
      </button>
    </footer>
    <footer v-else class="foot">
      <div class="slots">
        <label :for="`slots-${device.id}`">{{ t('device.slots') }}</label>
        <input
          :id="`slots-${device.id}`"
          type="number"
          min="0"
          step="1"
          inputmode="numeric"
          :value="slotValue"
          data-test="slots"
          @input="onSlotInput"
          @keydown.enter.prevent="saveSlots"
        />
        <button type="button" class="btn small" :disabled="!slotDirty" @click="saveSlots">
          {{ t('action.save') }}
        </button>
      </div>
      <button type="button" class="btn small danger" data-test="revoke" @click="revoke">
        {{ t('device.revoke') }}
      </button>
    </footer>
  </article>
</template>

<style scoped>
.device {
  display: grid;
  gap: var(--s5);
  align-content: start;
}

.device.warning {
  border-color: var(--warn-dot);
}

.head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s2) var(--s3);
}

.title {
  display: flex;
  align-items: center;
  gap: var(--s1);
  min-width: 0;
}

.title h2 {
  font-size: 1.12rem;
  overflow-wrap: anywhere;
}

/* A revoked device is history: the card stays but recedes. */
.revoked {
  opacity: 0.7;
}

.revoked-note {
  margin: 0;
  font-size: 0.9rem;
}

.revoked .title h2 {
  color: var(--muted);
  text-decoration: line-through;
}

.badges {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
}

.rename {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
  width: 100%;
}

.rename input {
  flex: 1 1 180px;
  width: auto;
}

.name-error {
  flex-basis: 100%;
}

.notice {
  display: flex;
  align-items: flex-start;
  gap: var(--s2);
  padding: var(--s3) var(--s4);
  border-radius: var(--radius-sm);
  background: var(--warn-bg);
  color: var(--warn-text);
}

.notice .icon {
  margin-top: 2px;
}

.checks {
  display: grid;
  gap: var(--s2);
}

.checks h3 {
  font-size: 0.82rem;
  color: var(--muted);
  font-weight: 600;
}

/* The limit list brings its own look. */
.checks ul:not(.limits) {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
}

.checks ul:not(.limits) > li {
  display: flex;
  align-items: flex-start;
  gap: var(--s3);
  padding: var(--s3) var(--s4);
}

.checks ul:not(.limits) > li + li {
  border-top: 1px solid var(--border);
}

.mark {
  flex: none;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 50%;
}

.mark.ok {
  background: var(--good-bg);
  color: var(--good-text);
}

.mark.bad {
  background: var(--bad-bg);
  color: var(--bad-text);
}

.mark.off {
  background: var(--neutral-bg);
  color: var(--neutral-text);
}

.check-text {
  display: grid;
  gap: 2px;
  min-width: 0;
}

.check-line {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s3);
}

.check-state {
  color: var(--bad-text);
  font-weight: 600;
  font-size: 0.87rem;
}

.absent .check-state {
  color: var(--muted);
}

.tag {
  padding: 0 var(--s2);
  border-radius: 999px;
  background: var(--neutral-bg);
  color: var(--neutral-text);
  font-size: 0.76rem;
  font-weight: 600;
}

.detail {
  color: var(--muted);
  font-size: 0.9rem;
  overflow-wrap: anywhere;
}

.signing summary {
  font-size: 0.9rem;
}

.signing-body {
  display: grid;
  gap: var(--s3);
}

/* One long line without spaces: it wraps anywhere and never widens the card. */
.key {
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  word-break: break-all;
  user-select: all;
}

.foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}

.slots {
  display: flex;
  align-items: center;
  gap: var(--s2);
}

.slots label {
  font-weight: 600;
  font-size: 0.9rem;
}

.slots input {
  width: 76px;
}
</style>
