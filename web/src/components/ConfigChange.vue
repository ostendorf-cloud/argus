<script setup lang="ts">
// The changes a version brings against the active one, and the button that activates it, or
// rolls back to it. Changes that loosen the sandbox, the permissions or the hooks sit in a
// box of their own with their own checkbox. The button stays off until it is ticked, and the
// server checks the confirmation again.
import { computed, ref } from 'vue'
import { api } from '../api/client'
import type { ConfigDiff, ConfigOverview, ConfigState } from '../api/types'
import { t, type MessageKey } from '../i18n'
import { shortCommit } from '../lib/format'
import { reportError } from '../state'
import ConfigFileDiff from './ConfigFileDiff.vue'

const props = defineProps<{ state: ConfigState; mode: 'activate' | 'rollback' }>()
const emit = defineEmits<{ changed: [overview: ConfigOverview] }>()

const open = ref(false)
const diff = ref<ConfigDiff | null>(null)
const loading = ref(false)
const confirmed = ref(false)
const busy = ref(false)
const failure = ref('')

const loosening = computed(() => diff.value?.loosening ?? [])
const needsConfirm = computed(() => loosening.value.length > 0)

// The pipeline changes that can weaken a gate come in groups. Each group has its own box and
// its own checkbox, and the server checks every one of them again.
const GROUPS = ['review', 'own-steps', 'pipelines'] as const
const gateGroups = computed(() =>
  GROUPS.map((group) => ({ group, items: (diff.value?.gates ?? []).filter((g) => g.group === group) })).filter(
    (g) => g.items.length > 0,
  ),
)
const gateConfirmed = ref<Record<string, boolean>>({})
const gatesDone = computed(() => gateGroups.value.every((g) => gateConfirmed.value[g.group] === true))

// A version with errors cannot be activated, and the server refuses it as well.
const canAct = computed(
  () =>
    props.state.valid &&
    diff.value !== null &&
    !busy.value &&
    (!needsConfirm.value || confirmed.value) &&
    gatesDone.value,
)

async function toggle(): Promise<void> {
  open.value = !open.value
  if (!open.value || diff.value !== null || loading.value) return
  loading.value = true
  failure.value = ''
  try {
    diff.value = await api.configDiff(props.state.id)
  } catch (cause) {
    failure.value = cause instanceof Error ? cause.message : String(cause)
  } finally {
    loading.value = false
  }
}

async function act(): Promise<void> {
  if (!canAct.value || diff.value === null) return
  busy.value = true
  failure.value = ''
  // The token belongs to the list on screen. Without a loosening item it is empty.
  const token = needsConfirm.value ? diff.value.loosening_token : ''
  const gates: Record<string, string> = {}
  for (const g of gateGroups.value) gates[g.group] = diff.value.gate_tokens[g.group] ?? ''
  try {
    const overview =
      props.mode === 'rollback'
        ? await api.rollbackConfig(token, gates)
        : await api.activateConfig(props.state.id, token, gates)
    emit('changed', overview)
  } catch (cause) {
    failure.value = cause instanceof Error ? cause.message : String(cause)
    reportError(cause)
  } finally {
    busy.value = false
  }
}

function kindLabel(kind: string): string {
  return t(`config.loosen.kind.${kind}` as MessageKey)
}

function gateKindLabel(kind: string): string {
  return t(`config.gate.kind.${kind}` as MessageKey)
}

// An empty side says what empty means for its kind: no text, or the setting of the workspace.
function gateSide(kind: string, text: string): string {
  if (text !== '') return text
  return kind === 'review-model-changed' || kind === 'review-effort-changed'
    ? t('config.gate.workspaceSetting')
    : t('config.gate.none')
}

function gateWhere(pipeline: string, step: string | undefined): string {
  if (pipeline === '') return ''
  return step ? `${pipeline} / ${step}` : pipeline
}
</script>

<template>
  <div class="stack tight" data-test="config-change">
    <div>
      <button
        type="button"
        class="btn small"
        :aria-expanded="open"
        :data-test="`config-toggle-${state.id}`"
        @click="toggle"
      >
        {{ open ? t('config.hideChanges') : t('config.showChanges') }}
      </button>
    </div>

    <div v-if="open" class="panel stack">
      <p v-if="loading" class="muted" role="status">{{ t('config.loadingChanges') }}</p>
      <p v-if="failure !== ''" class="form-error" role="alert" data-test="config-change-failure">{{ failure }}</p>

      <template v-if="diff">
        <p class="muted small" data-test="config-against">
          {{ diff.against === '' ? t('config.diffFirst') : t('config.diffAgainst', { commit: shortCommit(diff.against) }) }}
        </p>

        <section
          v-if="needsConfirm"
          class="loosen stack tight"
          aria-labelledby="loosen-title"
          data-test="config-loosening"
        >
          <h3 id="loosen-title">{{ t('config.loosen.title') }}</h3>
          <p class="small">{{ t('config.loosen.help') }}</p>
          <ul class="items">
            <li v-for="(item, index) in loosening" :key="index" data-test="config-loosen-item">
              <strong>{{ kindLabel(item.kind) }}</strong>
              <code class="value">{{ item.value }}</code>
            </li>
          </ul>
          <label class="check-label">
            <input v-model="confirmed" type="checkbox" data-test="config-loosen-confirm" />
            {{ t('config.loosen.confirm') }}
          </label>
        </section>

        <section
          v-for="g in gateGroups"
          :key="g.group"
          class="loosen stack tight"
          :aria-labelledby="`gate-title-${g.group}`"
          :data-test="`config-gate-${g.group}`"
        >
          <h3 :id="`gate-title-${g.group}`">{{ t(`config.gate.group.${g.group}.title` as MessageKey) }}</h3>
          <p class="small">{{ t(`config.gate.group.${g.group}.help` as MessageKey) }}</p>
          <ul class="items gates">
            <li v-for="(item, index) in g.items" :key="index" class="stack tight" data-test="config-gate-item">
              <strong>{{ gateKindLabel(item.kind) }}</strong>
              <span v-if="gateWhere(item.pipeline, item.step) !== ''" class="mono small">{{ gateWhere(item.pipeline, item.step) }}</span>
              <div class="sides">
                <div>
                  <span class="small">{{ t('config.gate.old') }}</span>
                  <pre class="side" data-test="config-gate-old">{{ gateSide(item.kind, item.old) }}</pre>
                </div>
                <div>
                  <span class="small">{{ t('config.gate.new') }}</span>
                  <pre class="side" data-test="config-gate-new">{{ gateSide(item.kind, item.new) }}</pre>
                </div>
              </div>
            </li>
          </ul>
          <label class="check-label">
            <input
              v-model="gateConfirmed[g.group]"
              type="checkbox"
              :data-test="`config-gate-confirm-${g.group}`"
            />
            {{ t('config.gate.confirm') }}
          </label>
        </section>

        <p v-if="diff.files.length === 0" class="muted" data-test="config-no-changes">{{ t('config.noChanges') }}</p>
        <ConfigFileDiff v-for="file in diff.files" :key="file.path" :file="file" />

        <p v-if="!state.valid" class="muted" data-test="config-invalid-help">{{ t('config.invalidHelp') }}</p>
        <div v-else>
          <p v-if="mode === 'rollback'" class="muted small">{{ t('config.rollbackHelp') }}</p>
          <button type="button" class="btn primary" :disabled="!canAct" data-test="config-act" @click="act">
            <template v-if="mode === 'rollback'">{{ busy ? t('config.rollingBack') : t('config.rollback') }}</template>
            <template v-else>{{ busy ? t('config.activating') : t('config.activate') }}</template>
          </button>
        </div>
      </template>
    </div>
  </div>
</template>

<style scoped>
.panel {
  padding: var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);
}

.loosen {
  padding: var(--s4);
  border: 2px solid var(--warn-text);
  border-radius: var(--radius-sm);
  background: var(--warn-bg);
  color: var(--warn-text);
}

.items {
  display: grid;
  gap: var(--s1);
  margin: 0;
  padding: 0;
  list-style: none;
}

.items li {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s1) var(--s3);
}

.value {
  min-width: 0;
  overflow-wrap: anywhere;
}

.gates li {
  display: grid;
}

.sides {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(14rem, 1fr));
  gap: var(--s3);
}

.side {
  margin: 0;
  padding: var(--s2);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface);
  color: var(--text);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: inherit;
}
</style>
