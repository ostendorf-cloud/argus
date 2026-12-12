<script setup lang="ts">
// The configuration repository of the user, on the profile page. The user names it here and
// reads its versions on the page of the versions.
import { computed, onMounted, ref } from 'vue'
import { api } from '../api/client'
import type { ConfigOverview, GitHubRepository } from '../api/types'
import { lp, t } from '../i18n'
import { confirmation } from '../lib/confirm'
import { attempt, reportError } from '../state'
import RepositoryPicker from './RepositoryPicker.vue'

const overview = ref<ConfigOverview | null>(null)
const choosing = ref(false)
const name = ref('')
const saving = ref(false)
const removing = ref(false)
const failure = ref('')

const current = computed(() => overview.value?.repository ?? '')

async function load(): Promise<void> {
  overview.value = (await attempt(() => api.config())) ?? null
  choosing.value = overview.value !== null && overview.value.repository === ''
}
onMounted(load)

function pick(repository: GitHubRepository): void {
  name.value = repository.name
  failure.value = ''
}

async function save(): Promise<void> {
  const wanted = name.value.trim()
  if (saving.value || wanted === '') return
  // Another repository replaces the versions of the current one.
  if (current.value !== '' && wanted.toLowerCase() !== current.value.toLowerCase()) {
    const sure = await confirmation.ask({
      title: t('confirm.configRepoSwitch.title'),
      message: t('confirm.configRepoSwitch.text'),
      confirmLabel: t('confirm.configRepoSwitch.action'),
      destructive: true,
    })
    if (!sure) return
  }
  saving.value = true
  failure.value = ''
  try {
    overview.value = await api.putConfigRepository(wanted)
    choosing.value = false
    name.value = ''
  } catch (cause) {
    // The server says in the language of the user why it refuses.
    failure.value = cause instanceof Error ? cause.message : String(cause)
  } finally {
    saving.value = false
  }
}

async function remove(): Promise<void> {
  if (removing.value) return
  const sure = await confirmation.ask({
    title: t('confirm.configRepoRemove.title'),
    message: t('confirm.configRepoRemove.text'),
    confirmLabel: t('confirm.configRepoRemove.action'),
    destructive: true,
  })
  if (!sure) return
  removing.value = true
  try {
    await api.deleteConfigRepository()
    await load()
  } catch (cause) {
    reportError(cause)
  } finally {
    removing.value = false
  }
}
</script>

<template>
  <section class="card stack" aria-labelledby="profile-config-repo" data-test="profile-config-repo">
    <h2 id="profile-config-repo">{{ t('profile.configRepo.title') }}</h2>
    <p class="muted">{{ t('profile.configRepo.help') }}</p>

    <template v-if="overview">
      <p v-if="current === ''" class="muted" data-test="config-repo-none">{{ t('profile.configRepo.none') }}</p>
      <template v-else>
        <p data-test="config-repo-current">
          {{ t('profile.configRepo.current', { name: current }) }}
        </p>
        <div class="row">
          <RouterLink class="btn primary" :to="lp('/knowledge/config')" data-test="config-repo-versions">
            {{ t('profile.configRepo.versions') }}
          </RouterLink>
          <button v-if="!choosing" type="button" class="btn" data-test="config-repo-change" @click="choosing = true">
            {{ t('profile.configRepo.change') }}
          </button>
          <button type="button" class="btn danger" :disabled="removing" data-test="config-repo-remove" @click="remove">
            {{ t('profile.configRepo.remove') }}
          </button>
        </div>
      </template>

      <form v-if="choosing" class="stack" data-test="config-repo-form" @submit.prevent="save">
        <RepositoryPicker allow-added @pick="pick" />
        <div class="field">
          <label for="config-repo-name">{{ t('profile.configRepo.nameLabel') }}</label>
          <input
            id="config-repo-name"
            v-model="name"
            type="text"
            autocapitalize="off"
            autocomplete="off"
            spellcheck="false"
            placeholder="owner/name"
            data-test="config-repo-name"
          />
        </div>
        <p v-if="failure !== ''" class="form-error" role="alert" data-test="config-repo-failure">{{ failure }}</p>
        <div>
          <button type="submit" class="btn primary" :disabled="saving || name.trim() === ''" data-test="config-repo-save">
            {{ saving ? t('profile.configRepo.saving') : t('profile.configRepo.save') }}
          </button>
        </div>
      </form>
    </template>
  </section>
</template>
