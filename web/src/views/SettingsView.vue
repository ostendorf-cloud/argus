<script setup lang="ts">
import LanguageChoice from '../components/LanguageChoice.vue'
import PageHeader from '../components/PageHeader.vue'
import PushToggle from '../components/PushToggle.vue'
import StepSettingsCard from '../components/StepSettingsCard.vue'
import ThemeChoice from '../components/ThemeChoice.vue'
import { computed } from 'vue'
import { locales, t } from '../i18n'
import {
  savingLearnings,
  savingOwnerLocale,
  savingPause,
  savingPlanReferences,
  setGlobalPause,
  setPlanReadsEarlierWork,
  setProposeLearnings,
  settings,
} from '../state'

// The name of the language in its own language, or the tag when the app has no such locale.
const ownerLanguage = computed(() => {
  const tag = settings.value?.owner_locale ?? ''
  return locales.find((entry) => entry.code === tag)?.name ?? tag
})

// The shell polls the settings, so this view only shows and changes them.
async function onPause(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  if (!(await setGlobalPause(wanted))) input.checked = !wanted
}

async function onLearnings(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  if (!(await setProposeLearnings(wanted))) input.checked = !wanted
}

async function onPlanReferences(event: Event): Promise<void> {
  const input = event.target as HTMLInputElement
  const wanted = input.checked
  if (!(await setPlanReadsEarlierWork(wanted))) input.checked = !wanted
}
</script>

<template>
  <PageHeader :title="t('nav.settings')" :description="t('settings.description')" width="narrow" />
  <div class="page narrow">
    <section class="card stack" aria-labelledby="settings-pause">
      <div class="row spread">
        <h2 id="settings-pause">{{ t('settings.pauseTitle') }}</h2>
        <label class="switch">
          <input
            type="checkbox"
            role="switch"
            data-test="global-pause"
            :checked="settings?.global_pause ?? false"
            :disabled="settings === null || savingPause"
            :aria-label="t('settings.pauseTitle')"
            @change="onPause"
          />
          <span aria-hidden="true">{{ settings?.global_pause ? t('state.on') : t('state.off') }}</span>
        </label>
      </div>
      <p class="muted">{{ t('settings.pauseText') }}</p>
      <p class="muted small">{{ t('settings.pauseNarrower') }}</p>
    </section>

    <StepSettingsCard />

    <section class="card stack" aria-labelledby="settings-learnings" data-test="settings-learnings">
      <div class="row spread">
        <h2 id="settings-learnings">{{ t('settings.learningsTitle') }}</h2>
        <label class="switch">
          <input
            type="checkbox"
            role="switch"
            data-test="propose-learnings"
            :checked="settings?.propose_learnings ?? true"
            :disabled="settings === null || savingLearnings"
            :aria-label="t('settings.learningsTitle')"
            @change="onLearnings"
          />
          <span aria-hidden="true">{{ (settings?.propose_learnings ?? true) ? t('state.on') : t('state.off') }}</span>
        </label>
      </div>
      <p class="muted">{{ t('settings.learningsText') }}</p>
    </section>

    <section class="card stack" aria-labelledby="settings-plan-references" data-test="settings-plan-references">
      <div class="row spread">
        <h2 id="settings-plan-references">{{ t('settings.planReferencesTitle') }}</h2>
        <label class="switch">
          <input
            type="checkbox"
            role="switch"
            data-test="plan-reads-earlier-work"
            :checked="settings?.plan_reads_earlier_work ?? true"
            :disabled="settings === null || savingPlanReferences"
            :aria-label="t('settings.planReferencesTitle')"
            @change="onPlanReferences"
          />
          <span aria-hidden="true">{{ (settings?.plan_reads_earlier_work ?? true) ? t('state.on') : t('state.off') }}</span>
        </label>
      </div>
      <p class="muted">{{ t('settings.planReferencesText') }}</p>
    </section>

    <section class="card stack" aria-labelledby="settings-push">
      <h2 id="settings-push">{{ t('settings.notifications') }}</h2>
      <p class="muted">{{ t('settings.notificationsText') }}</p>
      <PushToggle />
    </section>

    <section class="card stack" aria-labelledby="settings-theme">
      <h2 id="settings-theme">{{ t('theme.label') }}</h2>
      <p class="muted">{{ t('settings.themeText') }}</p>
      <div class="choice">
        <ThemeChoice />
      </div>
    </section>

    <section class="card stack" aria-labelledby="settings-language" data-test="settings-language">
      <h2 id="settings-language">{{ t('language.label') }}</h2>
      <p class="muted">{{ t('settings.languageText') }}</p>
      <div class="choice">
        <LanguageChoice />
      </div>
      <!-- The language of the texts sessions write to the owner. It follows the switch above. -->
      <dl class="facts" data-test="owner-language">
        <div>
          <dt>{{ t('settings.ownerLanguageTitle') }}</dt>
          <dd data-test="owner-language-name">
            {{ savingOwnerLocale ? t('settings.ownerLanguageSaving') : ownerLanguage }}
          </dd>
        </div>
      </dl>
      <p class="muted">{{ t('settings.ownerLanguageText') }}</p>
    </section>
  </div>
</template>

<style scoped>
.choice {
  max-width: 380px;
}
</style>
