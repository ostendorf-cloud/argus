<script setup lang="ts">
// Work that comes in from outside: the items that wait for the owner and the sources they come
// from. The text of an item is data of an outside system. It is shown as plain text, never as
// markup.
import { computed, nextTick, ref, watch } from 'vue'
import { api } from '../api/client'
import type { IntakeItem, IntakeSource, NewIntakeSource, Repository } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import IntakeSourceForm from '../components/IntakeSourceForm.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t, tn, type MessageKey } from '../i18n'
import { confirmation } from '../lib/confirm'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { intakeNewCount, reportError } from '../state'

const items = ref<IntakeItem[] | null>(null)
const sources = ref<IntakeSource[] | null>(null)
const repositories = ref<Repository[]>([])
const showDecided = ref(false)
const busy = ref(false)
/** Ids of the items whose text is open, and the whole text of those the list cut. */
const open = ref<string[]>([])
const fullText = ref<Record<string, string>>({})

const editing = ref<IntakeSource | 'new' | null>(null)
const shownKey = ref<{ source: IntakeSource; key: string } | null>(null)
const copied = ref(false)

async function load(): Promise<void> {
  const state = showDecided.value ? 'all' : 'new'
  try {
    const [list, found, repos] = await Promise.all([api.intakeItems(state), api.intakeSources(), api.repositories()])
    if (state !== (showDecided.value ? 'all' : 'new')) return
    items.value = list
    sources.value = found
    repositories.value = repos
    intakeNewCount.value = found.reduce((sum, source) => sum + source.new_items, 0)
  } catch (cause) {
    reportError(cause)
  }
}

const refresh = usePolling(load)
watch(showDecided, () => void load())

const waiting = computed(() => (items.value ?? []).filter((item) => item.state === 'new'))
const decided = computed(() => (items.value ?? []).filter((item) => item.state !== 'new'))

/** A link of an outside system opens only when it is http or https. */
function safeLink(link: string): string {
  return /^https?:\/\//i.test(link) ? link : ''
}

const stateKey = (state: IntakeItem['state']): MessageKey => `intake.state.${state}` as MessageKey

async function toggleText(item: IntakeItem): Promise<void> {
  if (open.value.includes(item.id)) {
    open.value = open.value.filter((id) => id !== item.id)
    return
  }
  open.value = [...open.value, item.id]
  if (item.body_truncated && fullText.value[item.id] === undefined) {
    try {
      fullText.value = { ...fullText.value, [item.id]: (await api.intakeItem(item.id)).body }
    } catch (cause) {
      reportError(cause)
    }
  }
}

const textOf = (item: IntakeItem): string => fullText.value[item.id] ?? item.body

async function run(call: () => Promise<unknown>): Promise<boolean> {
  busy.value = true
  try {
    await call()
    return true
  } catch (cause) {
    reportError(cause)
    return false
  } finally {
    busy.value = false
    await refresh()
  }
}

async function accept(item: IntakeItem): Promise<boolean> {
  const done = await run(async () => {
    const result = await api.acceptIntakeItem(item.id, item.version)
    decision.value = { kind: 'accepted', title: item.title, workItemId: result.work_item.id }
  })
  if (done) await focusDecision()
  if (!done) {
    // The item may have changed since the owner looked. The list was reloaded by run, and the
    // text read before is dropped, so the owner reads the new text before the next accept.
    const { [item.id]: _stale, ...rest } = fullText.value
    fullText.value = rest
    open.value = open.value.filter((entry) => entry !== item.id)
  }
  return done
}
async function reject(item: IntakeItem): Promise<boolean> {
  const done = await run(async () => {
    await api.rejectIntakeItem(item.id)
    decision.value = { kind: 'rejected', title: item.title, workItemId: '' }
  })
  if (done) await focusDecision()
  return done
}

// The item leaves the list. The message says where it went, and the focus goes there.
const decision = ref<{ kind: 'accepted' | 'rejected'; title: string; workItemId: string } | null>(null)
const decisionLine = ref<HTMLParagraphElement | null>(null)
async function focusDecision(): Promise<void> {
  await nextTick()
  decisionLine.value?.focus()
}

// A change of a source happens below the waiting items. This line says what happened.
const sourceNotice = ref('')
const sourceLine = ref<HTMLParagraphElement | null>(null)
async function say(text: string): Promise<void> {
  sourceNotice.value = text
  await nextTick()
  sourceLine.value?.focus()
}

async function save(body: NewIntakeSource): Promise<void> {
  const target = editing.value
  const done = await run(async () => {
    if (target === 'new') {
      const created = await api.addIntakeSource(body)
      if (created.key) shownKey.value = { source: created, key: created.key }
    } else if (target) {
      const { kind: _kind, ...patch } = body
      await api.patchIntakeSource(target.id, patch)
    }
  })
  if (done) {
    editing.value = null
    await say(t(target === 'new' ? 'intake.notice.added' : 'intake.notice.changed', { name: body.name }))
  }
}

async function setState(source: IntakeSource): Promise<boolean> {
  const pause = source.state === 'active'
  const done = await run(() => api.patchIntakeSource(source.id, { state: pause ? 'paused' : 'active' }))
  if (done) await say(t(pause ? 'intake.notice.paused' : 'intake.notice.resumed', { name: source.name }))
  return done
}

async function remove(source: IntakeSource): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.intakeRemove.title', { name: source.name }),
    message: t('confirm.intakeRemove.text'),
    confirmLabel: t('confirm.intakeRemove.action'),
    destructive: true,
  })
  if (!sure) return
  if (await run(() => api.removeIntakeSource(source.id))) await say(t('intake.notice.removed', { name: source.name }))
}

async function newKey(source: IntakeSource): Promise<void> {
  if (source.has_key) {
    const sure = await confirmation.ask({
      title: t('confirm.keyRotate.title'),
      message: t('confirm.keyRotate.text'),
      confirmLabel: t('confirm.keyRotate.action'),
      destructive: true,
    })
    if (!sure) return
  }
  copied.value = false
  await run(async () => {
    shownKey.value = await api.rotateIntakeKey(source.id)
  })
}

async function revoke(source: IntakeSource): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.keyRevoke.title'),
    message: t('confirm.keyRevoke.text'),
    confirmLabel: t('confirm.keyRevoke.action'),
    destructive: true,
  })
  if (!sure) return
  if (await run(() => api.revokeIntakeKey(source.id))) await say(t('intake.notice.revoked', { name: source.name }))
}

/** The curl call with a placeholder, never with a real key. */
function curlExample(source: IntakeSource): string {
  return [
    `curl -X POST ${window.location.origin}/api/v1/intake/${source.id}/items \\`,
    `  -H "Authorization: Bearer <your key>" \\`,
    `  -H "Content-Type: application/json" \\`,
    `  -d '{"external_id": "ALERT-1", "title": "Disk is almost full", "body": "Clean /var/log.", "link": "https://tracker.example/ALERT-1"}'`,
  ].join('\n')
}

async function copyKey(): Promise<void> {
  if (!shownKey.value) return
  try {
    await navigator.clipboard.writeText(shownKey.value.key)
    copied.value = true
  } catch {
    reportError(new Error(t('intake.copyKeyFailed')))
  }
}

function closeKey(): void {
  shownKey.value = null
  copied.value = false
}

const scopeText = (source: IntakeSource): string => {
  if (source.kind === 'api') return source.repository_name
  const chosen = source.github?.repositories ?? []
  return chosen.length === 0
    ? t('intake.scopeAll')
    : chosen.map((id) => repositories.value.find((repo) => repo.id === id)?.name ?? id).join(', ')
}
</script>

<template>
  <PageHeader :title="t('nav.intake')" :description="t('intake.description')" width="wide">
    <template #actions>
      <label class="check-label">
        <input v-model="showDecided" type="checkbox" data-test="show-decided" />
        {{ t('intake.showDecided') }}
      </label>
      <button type="button" class="btn primary" data-test="add-source" @click="editing = 'new'">
        <AppIcon name="plus" :size="18" />
        {{ t('intake.add') }}
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <SkeletonList v-if="items === null || sources === null" :rows="3" tall :label="t('intake.loading')" />

    <template v-else>
      <p v-if="sourceNotice !== ''" ref="sourceLine" class="card" role="status" tabindex="-1" data-test="source-notice">
        {{ sourceNotice }}
      </p>
      <section class="stack section" aria-labelledby="items-heading">
        <h2 id="items-heading" class="section-title">{{ t('intake.itemsHeading') }}</h2>
        <p v-if="decision" ref="decisionLine" class="card" role="status" tabindex="-1" data-test="decision-notice">
          <template v-if="decision.kind === 'accepted'">
            {{ t('intake.acceptedNotice', { title: decision.title }) }}
            <RouterLink :to="lp(`/work/${decision.workItemId}`)">{{ t('intake.openWorkItem') }}</RouterLink>
          </template>
          <template v-else>{{ t('intake.rejectedNotice', { title: decision.title }) }}</template>
        </p>
        <EmptyState
          v-if="waiting.length === 0"
          icon="intake"
          :title="t('intake.itemsEmptyTitle')"
          :hint="t('intake.itemsEmptyHint')"
          data-test="items-empty"
        />
        <article v-for="item in waiting" :key="item.id" class="card stack item" :data-test="`item-${item.external_id}`">
          <div class="row spread">
            <h3 class="item-title">{{ item.title }}</h3>
            <span class="badge neutral">{{ item.source_name }}</span>
          </div>
          <p class="muted small">
            {{ item.repository_name }} · {{ item.external_id }} · {{ t('intake.received', { time: formatDateTime(item.received_at) }) }}
          </p>
          <div v-if="open.includes(item.id)" class="stack">
            <p class="muted small">{{ t('intake.textNote') }}</p>
            <pre v-if="textOf(item) !== ''" class="intake-text" data-test="item-text">{{ textOf(item) }}</pre>
            <p v-else class="muted">{{ t('intake.noText') }}</p>
          </div>
          <div class="row actions">
            <button type="button" class="btn primary" :disabled="busy" data-test="accept" @click="accept(item)">
              {{ t('intake.accept') }}
            </button>
            <button type="button" class="btn" :disabled="busy" data-test="reject" @click="reject(item)">
              {{ t('intake.reject') }}
            </button>
            <button type="button" class="btn ghost" :aria-expanded="open.includes(item.id)" data-test="toggle-text" @click="toggleText(item)">
              {{ open.includes(item.id) ? t('intake.hideText') : t('intake.showText') }}
            </button>
            <a v-if="safeLink(item.link)" class="small" :href="safeLink(item.link)" target="_blank" rel="noopener noreferrer">
              {{ t('intake.openOriginal') }}
            </a>
          </div>
        </article>

        <template v-if="showDecided">
          <h3 class="section-title">{{ t('intake.decidedHeading') }}</h3>
          <p v-if="decided.length === 0" class="muted">{{ t('intake.decidedEmpty') }}</p>
          <ul v-else class="rows card" data-test="decided">
            <li v-for="item in decided" :key="item.id" class="row spread">
              <span>
                <RouterLink v-if="item.work_item_id" :to="lp(`/work/${item.work_item_id}`)">{{ item.title }}</RouterLink>
                <template v-else>{{ item.title }}</template>
                <span class="muted small"> · {{ item.source_name }} · {{ item.external_id }}</span>
                <span v-if="item.ignored_updates" class="muted small"> · {{ tn('count.ignoredUpdates', item.ignored_updates) }}</span>
              </span>
              <span class="badge" :class="item.state === 'accepted' ? 'good' : 'neutral'">{{ t(stateKey(item.state)) }}</span>
            </li>
          </ul>
        </template>
      </section>

      <section class="stack section" aria-labelledby="sources-heading">
        <h2 id="sources-heading" class="section-title">{{ t('intake.sourcesHeading') }}</h2>
        <EmptyState
          v-if="sources.length === 0"
          icon="intake"
          :title="t('intake.sourcesEmptyTitle')"
          :hint="t('intake.sourcesEmptyHint')"
          data-test="sources-empty"
        >
          <button type="button" class="btn primary" @click="editing = 'new'">{{ t('intake.add') }}</button>
        </EmptyState>

        <article v-for="source in sources" :key="source.id" class="card stack" :data-test="`source-${source.name}`">
          <div class="row spread">
            <h3 class="item-title">{{ source.name }}</h3>
            <span class="row">
              <span class="badge neutral">{{ t(source.kind === 'api' ? 'intake.kind.api' : 'intake.kind.github_issues') }}</span>
              <span class="badge" :class="source.state === 'active' ? 'good' : 'warn'">
                {{ source.state === 'active' ? t('state.active') : t('state.paused') }}
              </span>
            </span>
          </div>
          <p class="muted small">
            {{ t(source.mode === 'auto' ? 'intake.mode.auto' : 'intake.mode.inbox') }} · {{ scopeText(source) }}
            <template v-if="source.new_items"> · {{ tn('count.intakeNew', source.new_items) }}</template>
          </p>
          <p v-if="source.github" class="muted small">
            {{ t('intake.sourceLabel', { label: source.github.label }) }}
            <template v-if="source.github.other_authors"> · {{ t('intake.sourceOtherAuthors') }}</template>
            <template v-else> · {{ t('intake.sourceOwnerOnly') }}</template>
          </p>
          <p v-if="source.hooks_without_issues?.length" class="notice small" data-test="hooks-stale">
            {{ t('intake.hooksStale', { repositories: (source.hooks_without_issues ?? []).join(', ') }) }}
          </p>

          <p v-if="source.skipped.count > 0" class="notice small" data-test="skipped">
            {{ tn('count.intakeSkipped', source.skipped.count) }}.
            {{ t('intake.skippedLast', { reason: source.skipped.reason, time: formatDateTime(source.skipped.at) }) }}
            <a v-if="safeLink(source.skipped.link)" :href="safeLink(source.skipped.link)" target="_blank" rel="noopener noreferrer">
              {{ t('intake.skippedOpen') }}
            </a>
          </p>

          <div v-if="source.kind === 'api'" class="stack">
            <p class="small" data-test="key-state">
              {{ source.has_key ? t('intake.key.hint', { hint: source.key_hint }) : t('intake.key.none') }}
            </p>
            <p class="muted small">{{ t('intake.api.text') }}</p>
            <pre class="codeblock" tabindex="0" data-test="curl">{{ curlExample(source) }}</pre>
            <p class="muted small">{{ t('intake.api.note') }}</p>
          </div>

          <div class="row actions">
            <button type="button" class="btn small" :disabled="busy" data-test="toggle-state" @click="setState(source)">
              {{ source.state === 'active' ? t('action.pause') : t('action.resume') }}
            </button>
            <button type="button" class="btn small" :disabled="busy" data-test="edit-source" @click="editing = source">
              {{ t('intake.edit') }}
            </button>
            <template v-if="source.kind === 'api'">
              <button type="button" class="btn small" :disabled="busy" data-test="new-key" @click="newKey(source)">
                {{ t('intake.key.new') }}
              </button>
              <button v-if="source.has_key" type="button" class="btn small danger" :disabled="busy" data-test="revoke-key" @click="revoke(source)">
                {{ t('intake.key.revoke') }}
              </button>
            </template>
            <button type="button" class="btn small danger" :disabled="busy" data-test="remove-source" @click="remove(source)">
              {{ t('intake.remove') }}
            </button>
          </div>
        </article>
      </section>
    </template>
  </div>

  <ModalDialog
    :open="editing !== null"
    :label="editing === 'new' ? t('intake.form.addTitle') : t('intake.form.editTitle')"
    @close="editing = null"
  >
    <IntakeSourceForm
      v-if="editing !== null"
      :repositories="repositories"
      :source="editing === 'new' ? undefined : editing"
      :busy="busy"
      @save="save"
      @cancel="editing = null"
    />
  </ModalDialog>

  <ModalDialog :open="shownKey !== null" :label="t('intake.key.shownTitle')" @close="closeKey">
    <div v-if="shownKey" class="stack form">
      <p>{{ t('intake.key.shownText', { name: shownKey.source.name }) }}</p>
      <pre class="codeblock" tabindex="0" data-test="shown-key">{{ shownKey.key }}</pre>
      <div class="row">
        <button type="button" class="btn small" data-test="copy-key" @click="copyKey">
          <AppIcon name="copy" :size="16" />
          {{ t('intake.copyKey') }}
        </button>
        <span v-if="copied" class="small" role="status">{{ t('device.copied') }}</span>
      </div>
      <div class="row form-actions">
        <button type="button" class="btn primary" data-test="close-key" @click="closeKey">{{ t('action.done') }}</button>
      </div>
    </div>
  </ModalDialog>
</template>

<style scoped>
.section {
  margin-bottom: var(--s6);
}

.item-title {
  font-size: 1.05rem;
  overflow-wrap: anywhere;
}

.actions {
  flex-wrap: wrap;
  gap: var(--s2);
}

.intake-text {
  margin: 0;
  padding: var(--s3);
  max-height: 24rem;
  overflow: auto;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
  font: inherit;
  background: var(--bg-side);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
}

.notice {
  padding: var(--s2) var(--s3);
  background: var(--warn-bg);
  color: var(--warn-text);
  border-radius: var(--radius-sm);
}
</style>
