<script setup lang="ts">
import { computed, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api } from '../api/client'
import type { GitHubRepository, IdentityProfile, Repository, Webhook } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import EmptyState from '../components/EmptyState.vue'
import LoadFailed from '../components/LoadFailed.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import RepositoryAdvanced from '../components/RepositoryAdvanced.vue'
import RepositoryPicker from '../components/RepositoryPicker.vue'
import SkeletonList from '../components/SkeletonList.vue'
import TabBar from '../components/TabBar.vue'
import { lp, t, tn } from '../i18n'
import { confirmation } from '../lib/confirm'
import { serverFeatures } from '../lib/config'
import { formatDate } from '../lib/format'
import { usePolling } from '../lib/poll'
import { isForeignPreset } from '../lib/repositoryPolicy'
import { reportError } from '../state'

/** The scope the second authorization adds to the GitHub login. */
const HOOK_SCOPE = 'admin:repo_hook'

const repositories = ref<Repository[] | null>(null)
const failed = ref(false)
const profiles = ref<IdentityProfile[]>([])
const form = reactive({ name: '', default_branch: '', profile_id: '', webhook: false })
const formOpen = ref(false)
const busy = ref(false)
const problem = ref('')

async function load(): Promise<void> {
  try {
    const [list, profile] = await Promise.all([api.repositories(), api.profile()])
    repositories.value = list
    profiles.value = profile.profiles
    failed.value = false
  } catch (cause) {
    failed.value = true
    reportError(cause)
  }
}

function retry(): void {
  failed.value = false
  void load()
}

/** The form starts with the default profile, as often as it opens. */
function openForm(): void {
  form.profile_id = profiles.value.find((entry) => entry.default)?.id ?? ''
  formOpen.value = true
}

async function setProfile(repository: Repository, event: Event): Promise<void> {
  const select = event.target as HTMLSelectElement
  const before = repository.profile_id
  try {
    const updated = await api.patchRepository(repository.id, { profile_id: select.value })
    repository.profile_id = updated.profile_id
    repository.profile_label = updated.profile_label
  } catch (cause) {
    select.value = before
    reportError(cause)
  }
}

const refresh = usePolling(load)

// The settings dialog of one repository. The address carries it: ?settings=<id> opens it again
// after a reload or from a shared link. Opening adds a history entry, so Back closes it.
const route = useRoute()
const router = useRouter()
const settingsId = computed(() => {
  const value = route.query.settings
  return typeof value === 'string' ? value : ''
})
const settingsRepository = computed(() => repositories.value?.find((r) => r.id === settingsId.value) ?? null)
const settingsTab = ref('general')
const forkDirty = ref(false)
const pushedSettings = ref(false)
const settingsTabs = computed(() => [
  { id: 'general', label: t('repo.settings.general') },
  { id: 'advanced', label: t('repo.advanced.summary') },
])

function openSettings(repository: Repository): void {
  pushedSettings.value = true
  void router.push({ query: { ...route.query, settings: repository.id } })
}

/** Closing asks first while the fork field holds text that is not saved. */
async function closeSettings(): Promise<void> {
  if (forkDirty.value) {
    const sure = await confirmation.ask({
      title: t('confirm.forkDiscard.title'),
      message: t('confirm.forkDiscard.text'),
      confirmLabel: t('confirm.forkDiscard.action'),
      destructive: true,
    })
    if (!sure) return
  }
  forkDirty.value = false
  if (pushedSettings.value) {
    pushedSettings.value = false
    router.back()
    return
  }
  const { settings: _settings, ...rest } = route.query
  void router.replace({ query: rest })
}

// A new dialog starts on the first tab. An address that names no repository of the list is dropped.
watch(settingsId, (id) => {
  settingsTab.value = 'general'
  forkDirty.value = false
  if (id === '') pushedSettings.value = false
})
watch(
  () => repositories.value !== null && settingsId.value !== '' && settingsRepository.value === null,
  (unknown) => {
    if (!unknown) return
    const { settings: _settings, ...rest } = route.query
    void router.replace({ query: rest })
  },
)

function hasFork(repository: Repository): boolean {
  return repository.policy.fork !== ''
}

/** A repository picked from the list fills the two fields. The owner can still change them. */
function pick(repository: GitHubRepository): void {
  form.name = repository.name
  form.default_branch = repository.default_branch
  problem.value = ''
}

async function add(): Promise<void> {
  problem.value = ''
  const name = form.name.trim()
  if (!/^[^/\s]+\/[^/\s]+$/.test(name)) {
    problem.value = t('repo.nameInvalid')
    return
  }
  busy.value = true
  try {
    const wantsHook = serverFeatures.webhooks && form.webhook
    const added = await api.addRepository({
      name,
      default_branch: form.default_branch.trim(),
      profile_id: form.profile_id,
      ...(wantsHook ? { webhook: true } : {}),
    })
    form.name = ''
    form.default_branch = ''
    form.webhook = false
    formOpen.value = false
    await refresh()
    if (wantsHook && added.webhook.state === 'needs_scope') void startScope(added)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

/**
 * The GitHub login lacks the scope for webhooks. A second authorization adds it and comes back
 * to this page, which then creates the hook. The page asks first, as it leaves the app.
 */
async function startScope(repository: Repository): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.hookScope.title'),
    message: t('confirm.hookScope.text'),
    confirmLabel: t('confirm.hookScope.action'),
    destructive: false,
  })
  if (!sure) return
  const back = lp(`/repositories?webhook=${encodeURIComponent(repository.id)}`)
  window.location.assign(`/auth/github/scope?scope=${encodeURIComponent(HOOK_SCOPE)}&next=${encodeURIComponent(back)}`)
}

const hookBusy = ref('')

/** Creates the webhook of a repository, or sends the user through the second authorization. */
async function createHook(repository: Repository): Promise<void> {
  hookBusy.value = repository.id
  try {
    const updated = await api.createWebhook(repository.id)
    repository.webhook = updated.webhook
    if (updated.webhook.state === 'needs_scope') void startScope(repository)
  } catch (cause) {
    reportError(cause)
  } finally {
    hookBusy.value = ''
  }
}

async function removeHook(repository: Repository): Promise<void> {
  hookBusy.value = repository.id
  try {
    const updated = await api.removeWebhook(repository.id)
    repository.webhook = updated.webhook
  } catch (cause) {
    // GitHub refused. The hook stays, and the error says why.
    reportError(cause)
  } finally {
    hookBusy.value = ''
  }
}

/** The line under the state: what to do about a hook that does not work. */
function hookHelp(hook: Webhook): string {
  if (hook.state === 'failed' && hook.reason_code === 'permission') {
    if (hook.token_kind === 'classic') return t('repo.hookNeedClassic')
    if (hook.token_kind === 'fine_grained') return t('repo.hookNeedFine')
    return t('repo.hookNeedAdmin')
  }
  if (hook.state === 'failed') return t('repo.hookFailed', { reason: hook.reason })
  if (hook.state === 'no_deliveries') return t('repo.hookSilent')
  if (hook.state === 'pending') return t('repo.hookWaiting')
  return ''
}

const hookBadge: Record<string, string> = {
  verified: 'good',
  pending: 'warn',
  no_deliveries: 'warn',
  failed: 'bad',
}

// Back from the second authorization: ?webhook=<id> asks for the hook of that repository.
// ?scope_denied=1 says that the user did not grant the scope: the page tells so and asks for
// no hook, which would only send the user to GitHub again.
onMounted(async () => {
  const params = new URLSearchParams(window.location.search)
  const wanted = params.get('webhook')
  const denied = params.get('scope_denied') === '1'
  if (!wanted && !denied) return
  window.history.replaceState(window.history.state, '', window.location.pathname)
  if (denied) {
    reportError(new Error(t('repo.hookScopeDenied')))
    return
  }
  if (!wanted) return
  await load()
  const repository = repositories.value?.find((r) => r.id === wanted)
  if (repository && serverFeatures.webhooks) await createHook(repository)
})

const knowledgeBusy = ref('')

/** The text for the code of a failed read. A code the app does not know shows the general text. */
function errorText(code: string): string {
  switch (code) {
    case 'not_found':
      return t('repo.knowledge.errorNotFound')
    case 'token':
      return t('repo.knowledge.errorToken')
    case 'rate_limited':
      return t('repo.knowledge.errorRateLimited')
    case 'truncated':
      return t('repo.knowledge.errorTruncated')
    case 'unexpected':
      return t('repo.knowledge.errorUnexpected')
    default:
      return t('repo.knowledge.errorFailed')
  }
}

/** True when the repository has the three files that make it readable for any agent. */
function hasAllAgentFiles(knowledge: Repository['knowledge']): boolean {
  return knowledge.has_agents_md && knowledge.has_claude_md && knowledge.has_skills_link
}

/** "Prepare this repository" shows while a read found something missing and no item adds it. */
function canPrepare(repository: Repository): boolean {
  const { knowledge, policy } = repository
  // The item adds agent files and the folder of the skills, so both settings must allow it.
  return policy.write_agent_files && policy.write_skills && knowledge.indexed && !hasAllAgentFiles(knowledge) && !knowledge.prepare_open
}

/** Makes the work item that adds the agent files. A 409 says one is open already. */
async function prepare(repository: Repository): Promise<void> {
  knowledgeBusy.value = repository.id
  try {
    await api.prepareRepository(repository.id)
  } catch (cause) {
    reportError(cause)
  } finally {
    knowledgeBusy.value = ''
  }
  await refresh()
}

/** Reads the agent files of the repository now. */
async function refreshKnowledge(repository: Repository): Promise<void> {
  knowledgeBusy.value = repository.id
  try {
    repository.knowledge = await api.refreshRepositoryKnowledge(repository.id)
  } catch (cause) {
    reportError(cause)
  } finally {
    knowledgeBusy.value = ''
  }
}

async function setPaused(repository: Repository, event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  try {
    const updated = await api.patchRepository(repository.id, { paused: wanted })
    repository.paused = updated.paused
  } catch (cause) {
    input.checked = !wanted
    reportError(cause)
  }
}

async function remove(repository: Repository): Promise<void> {
  const sure = await confirmation.ask({
    title: t('confirm.repoRemove.title', { name: repository.name }),
    message: t('confirm.repoRemove.text'),
    confirmLabel: t('confirm.repoRemove.action'),
    destructive: true,
  })
  if (!sure) return
  try {
    await api.removeRepository(repository.id)
    await refresh()
  } catch (cause) {
    // A 409 names the unfinished work items. The list stays as it is.
    reportError(cause)
  }
}
</script>

<template>
  <PageHeader :title="t('nav.repositories')" :description="t('repo.description')" width="wide">
    <template #actions>
      <button type="button" class="btn primary" data-test="add-repository" @click="openForm">
        <AppIcon name="plus" :size="18" />
        {{ t('repo.add') }}
      </button>
    </template>
  </PageHeader>

  <div class="page wide">
    <LoadFailed v-if="repositories === null && failed" @retry="retry" />
    <SkeletonList v-else-if="repositories === null" :rows="3" :label="t('repo.loading')" />

    <EmptyState
      v-else-if="repositories.length === 0"
      icon="repositories"
      :title="t('repo.emptyTitle')"
      :hint="t('repo.emptyHint')"
    >
      <button type="button" class="btn primary" @click="openForm">{{ t('repo.add') }}</button>
    </EmptyState>

    <div v-else class="table-card">
      <table class="data tight">
        <thead>
          <tr>
            <th scope="col">{{ t('repo.colRepository') }}</th>
            <th scope="col" class="fit">{{ t('repo.defaultBranch') }}</th>
            <th scope="col" class="fit">{{ t('repo.colProfile') }}</th>
            <th scope="col" class="fit extra">{{ t('repo.colConcept') }}</th>
            <th scope="col">{{ t('repo.colAgentFiles') }}</th>
            <th v-if="serverFeatures.webhooks" scope="col" class="fit">{{ t('repo.colWebhook') }}</th>
            <th scope="col" class="fit">{{ t('repo.colState') }}</th>
            <th scope="col" class="fit"><span class="sr-only">{{ t('state.actions') }}</span></th>
          </tr>
        </thead>
        <tbody>
          <template v-for="repository in repositories" :key="repository.id">
          <tr>
            <th scope="row">
              <span class="primary">{{ repository.name }}</span>
              <span class="sub">{{ t('repo.addedOn', { time: formatDate(repository.created_at) }) }}</span>
              <span v-if="isForeignPreset(repository.policy) || hasFork(repository)" class="row marks">
                <span v-if="isForeignPreset(repository.policy)" class="badge warn" data-test="badge-careful">{{
                  t('repo.settings.careful')
                }}</span>
                <span v-if="hasFork(repository)" class="badge" data-test="badge-fork">{{
                  t('repo.settings.fork', { name: repository.policy.fork })
                }}</span>
              </span>
            </th>
            <td :data-label="t('repo.defaultBranch')">
              <span class="mono">{{ repository.default_branch }}</span>
            </td>
            <td :data-label="t('repo.colProfile')" data-test="repository-profile-label">
              {{ repository.profile_label }}
            </td>
            <td :data-label="t('repo.colConcept')" class="nowrap extra">
              <span v-if="repository.knowledge.has_concept">{{ t('repo.conceptFile') }}</span>
              <span v-else class="muted">{{ t('repo.noConcept') }}</span>
            </td>
            <td :data-label="t('repo.colAgentFiles')" data-test="knowledge-cell">
              <!-- Text from the repository stays out of this cell: only counts and fixed names show. -->
              <span v-if="!repository.knowledge.indexed" class="muted" data-test="knowledge-unread">{{
                repository.knowledge.refreshing ? t('repo.knowledge.reading') : t('repo.knowledge.unread')
              }}</span>
              <span v-else class="row marks" data-test="knowledge-marks">
                <span class="badge" :class="repository.knowledge.has_agents_md ? 'good' : 'warn'" data-test="mark-agents">{{
                  repository.knowledge.has_agents_md ? 'AGENTS.md' : t('repo.knowledge.noAgents')
                }}</span>
                <span class="badge" :class="repository.knowledge.has_claude_md ? 'good' : 'warn'" data-test="mark-claude">{{
                  repository.knowledge.has_claude_md ? 'CLAUDE.md' : t('repo.knowledge.noClaude')
                }}</span>
                <span class="badge" :class="repository.knowledge.has_skills_link ? 'good' : 'warn'" data-test="mark-link">{{
                  repository.knowledge.has_skills_link ? t('repo.knowledge.link') : t('repo.knowledge.noLink')
                }}</span>
                <span class="badge" data-test="mark-skills">{{ tn('count.skills', repository.knowledge.skill_count) }}</span>
                <span v-if="repository.knowledge.skill_problems > 0" class="badge bad" data-test="mark-problems">{{
                  t('repo.knowledge.problems', { count: repository.knowledge.skill_problems })
                }}</span>
              </span>
              <span v-if="repository.knowledge.error !== ''" class="sub form-error" data-test="knowledge-error">{{
                t('repo.knowledge.error', { reason: errorText(repository.knowledge.error) })
              }}</span>
              <span v-if="repository.knowledge.instruction_link" class="sub" data-test="instruction-link-hint">{{
                t('repo.knowledge.instructionLink')
              }}</span>
              <span v-if="repository.knowledge.note !== ''" class="sub" data-test="knowledge-note">{{
                repository.knowledge.note
              }}</span>
              <span v-if="repository.knowledge.prepare_open" class="sub" data-test="prepare-open">
                {{ t('repo.knowledge.prepareOpen') }}
                <RouterLink :to="lp('/work')">{{ t('repo.knowledge.toWork') }}</RouterLink>
              </span>
              <span class="btn-group">
                <button
                  v-if="canPrepare(repository)"
                  type="button"
                  class="btn small"
                  data-test="prepare"
                  :disabled="knowledgeBusy === repository.id"
                  :title="t('repo.knowledge.prepareHelp')"
                  :aria-label="t('repo.knowledge.prepareLabel', { name: repository.name })"
                  @click="prepare(repository)"
                >
                  {{ t('repo.knowledge.prepare') }}
                </button>
                <button
                  type="button"
                  class="btn small"
                  data-test="knowledge-refresh"
                  :disabled="knowledgeBusy === repository.id || repository.knowledge.refreshing"
                  :aria-label="t('repo.knowledge.refreshLabel', { name: repository.name })"
                  @click="refreshKnowledge(repository)"
                >
                  {{ t('repo.knowledge.refresh') }}
                </button>
              </span>
            </td>
            <td v-if="serverFeatures.webhooks" :data-label="t('repo.colWebhook')" data-test="webhook-cell">
              <span v-if="repository.webhook.state === 'off'" class="muted" :title="t('repo.hookOffHelp')">{{ t('repo.hookOff') }}</span>
              <span v-else-if="repository.webhook.state === 'needs_scope'" class="badge warn">{{
                t('repo.hookNeedsScope')
              }}</span>
              <span v-else class="badge" :class="hookBadge[repository.webhook.state]" data-test="webhook-state">{{
                t(`repo.hook.${repository.webhook.state}`)
              }}</span>
            </td>
            <td :data-label="t('repo.colState')">
              <span
                class="badge"
                :class="repository.paused ? 'warn' : 'good'"
                :title="repository.paused ? t('repo.pausedHelp') : t('repo.activeHelp')"
                data-test="state-badge"
                >{{
                repository.paused ? t('state.paused') : t('state.active')
              }}</span>
            </td>
            <td class="right nowrap">
              <span class="btn-group actions-stack">
                <button
                  type="button"
                  class="btn small"
                  data-test="open-settings"
                  :aria-label="t('repo.settings.openLabel', { name: repository.name })"
                  @click="openSettings(repository)"
                >
                  {{ t('repo.settings.open') }}
                </button>
                <RouterLink
                  v-if="repository.knowledge.has_concept || repository.policy.write_concept"
                  class="btn small"
                  data-test="concept-link"
                  :to="lp(`/repositories/${repository.id}/concept`)"
                >
                  <AppIcon name="book" :size="16" />
                  {{ repository.knowledge.has_concept ? t('repo.openConcept') : t('repo.writeConcept') }}
                </RouterLink>
                <button
                  type="button"
                  class="btn small danger"
                  data-test="remove-repository"
                  :aria-label="t('repo.removeLabel', { name: repository.name })"
                  @click="remove(repository)"
                >
                  {{ t('repo.remove') }}
                </button>
              </span>
            </td>
          </tr>
          </template>
        </tbody>
      </table>
    </div>
  </div>

  <ModalDialog :open="formOpen" :label="t('repo.add')" @close="formOpen = false">
    <form class="stack form" novalidate @submit.prevent="add">
      <p class="muted small" data-test="required-note">{{ t('form.requiredNote') }}</p>
      <RepositoryPicker v-if="formOpen" @pick="pick" />
      <div class="field">
        <label for="repo-name">{{ t('repo.name') }}</label>
        <input
          id="repo-name"
          v-model="form.name"
          type="text"
          placeholder="owner/repo"
          autocapitalize="off"
          autocomplete="off"
          spellcheck="false"
          required
          :disabled="busy"
        />
        <span class="hint">{{ t('repo.nameHint') }}</span>
      </div>
      <div class="field">
        <label for="repo-branch">{{ t('repo.defaultBranch') }}</label>
        <input
          id="repo-branch"
          v-model="form.default_branch"
          type="text"
          placeholder="main"
          autocapitalize="off"
          autocomplete="off"
          spellcheck="false"
          :disabled="busy"
        />
        <span class="hint">{{ t('repo.branchHint') }}</span>
      </div>
      <div class="field">
        <label for="repo-profile">{{ t('repo.profile') }}</label>
        <select id="repo-profile" v-model="form.profile_id" data-test="new-repository-profile" :disabled="busy">
          <option v-for="entry in profiles" :key="entry.id" :value="entry.id">
            {{ entry.default ? t('profiles.defaultOption', { label: entry.label }) : entry.label }}
          </option>
        </select>
        <span class="hint">{{ t('repo.profileHint') }}</span>
      </div>
      <div v-if="serverFeatures.webhooks" class="field">
        <label class="check-label" for="repo-webhook">
          <input id="repo-webhook" v-model="form.webhook" type="checkbox" data-test="webhook-checkbox" :disabled="busy" />
          {{ t('repo.hookCheckbox') }}
        </label>
        <span class="hint">{{ t('repo.hookHint') }}</span>
      </div>
      <p v-if="problem !== ''" class="form-error" role="alert">{{ problem }}</p>
      <div class="row form-actions">
        <button type="submit" class="btn primary" :disabled="busy">{{ t('repo.add') }}</button>
        <button type="button" class="btn" :disabled="busy" @click="formOpen = false">
          {{ t('action.cancel') }}
        </button>
      </div>
    </form>
  </ModalDialog>

  <ModalDialog
    :open="settingsRepository !== null"
    :label="t('repo.settings.title', { name: settingsRepository?.name ?? '' })"
    wide
    @close="closeSettings"
  >
    <div v-if="settingsRepository" class="stack settings" data-test="settings-dialog">
      <TabBar v-model="settingsTab" :tabs="settingsTabs" :label="t('repo.settings.tabs')" id-prefix="repo-settings" />

      <div
        v-if="settingsTab === 'general'"
        id="repo-settings-panel-general"
        class="stack"
        role="tabpanel"
        aria-labelledby="repo-settings-tab-general"
      >
        <div class="field">
          <label for="settings-profile">{{ t('repo.profile') }}</label>
          <select
            id="settings-profile"
            :value="settingsRepository.profile_id"
            data-test="repository-profile"
            @change="setProfile(settingsRepository, $event)"
          >
            <option v-for="entry in profiles" :key="entry.id" :value="entry.id">
              {{ entry.default ? t('profiles.defaultOption', { label: entry.label }) : entry.label }}
            </option>
          </select>
          <span class="hint">{{ t('repo.profileHint') }}</span>
        </div>

        <div class="field">
          <label class="switch">
            <input
              type="checkbox"
              role="switch"
              data-test="pause-switch"
              :checked="settingsRepository.paused"
              :aria-label="t('repo.pauseLabel', { name: settingsRepository.name })"
              @change="setPaused(settingsRepository, $event)"
            />
            <!-- The switch is on while the repository is paused, so the text names what the switch does. -->
            <span aria-hidden="true">{{ t('state.paused') }}</span>
          </label>
          <span class="hint" data-test="pause-help">{{ t('repo.pausedHelp') }}</span>
        </div>

        <div v-if="serverFeatures.webhooks" class="field" data-test="settings-webhook">
          <span class="label">{{ t('repo.colWebhook') }}</span>
          <span v-if="settingsRepository.webhook.state === 'off'" class="muted" :title="t('repo.hookOffHelp')">{{ t('repo.hookOff') }}</span>
          <span v-else-if="settingsRepository.webhook.state === 'needs_scope'" class="badge warn">{{
            t('repo.hookNeedsScope')
          }}</span>
          <span
            v-else
            class="badge"
            :class="hookBadge[settingsRepository.webhook.state]"
            data-test="settings-webhook-state"
            >{{ t(`repo.hook.${settingsRepository.webhook.state}`) }}</span
          >
          <span v-if="hookHelp(settingsRepository.webhook) !== ''" class="hint" data-test="webhook-help">{{
            hookHelp(settingsRepository.webhook)
          }}</span>
          <span class="btn-group">
            <button
              v-if="settingsRepository.webhook.state === 'off' || settingsRepository.webhook.state === 'needs_scope'"
              type="button"
              class="btn small"
              data-test="webhook-create"
              :disabled="hookBusy === settingsRepository.id"
              :aria-label="t('repo.hookCreateLabel', { name: settingsRepository.name })"
              @click="createHook(settingsRepository)"
            >
              {{ t('repo.hookCreate') }}
            </button>
            <template v-else>
              <button
                v-if="settingsRepository.webhook.state !== 'verified'"
                type="button"
                class="btn small"
                data-test="webhook-recreate"
                :disabled="hookBusy === settingsRepository.id"
                :aria-label="t('repo.hookRecreateLabel', { name: settingsRepository.name })"
                @click="createHook(settingsRepository)"
              >
                {{ t('repo.hookRecreate') }}
              </button>
              <button
                type="button"
                class="btn small"
                data-test="webhook-remove"
                :disabled="hookBusy === settingsRepository.id"
                :aria-label="t('repo.hookRemoveLabel', { name: settingsRepository.name })"
                @click="removeHook(settingsRepository)"
              >
                {{ t('repo.hookRemove') }}
              </button>
            </template>
          </span>
        </div>
      </div>

      <!-- Hidden, not removed: an unsaved fork stays in the field when the tab changes. -->
      <div
        v-show="settingsTab === 'advanced'"
        id="repo-settings-panel-advanced"
        role="tabpanel"
        aria-labelledby="repo-settings-tab-advanced"
      >
        <RepositoryAdvanced
          :repository="settingsRepository"
          @changed="settingsRepository.policy = $event"
          @dirty="forkDirty = $event"
        />
      </div>
    </div>
  </ModalDialog>
</template>

<style scoped>
/* The marks wrap inside a narrow cell. */
.marks {
  flex-wrap: wrap;
  gap: var(--s2);
}
</style>
