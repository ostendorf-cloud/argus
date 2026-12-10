<script setup lang="ts">
// "Change the pipelines": the owner types what should change. Argus makes a work item in the
// configuration repository, a session edits the files and the result is a pull request there.
import { computed, ref } from 'vue'
import { api } from '../api/client'
import { lp, t } from '../i18n'
import { reportError } from '../state'

// The same cap as the server.
const MAX_INSTRUCTION = 4000

const props = defineProps<{ hasRepository: boolean }>()

const text = ref('')
const busy = ref(false)
const tried = ref(false)
const created = ref('')

const problem = computed<'empty' | 'long' | null>(() => {
  const value = text.value.trim()
  if (value === '') return 'empty'
  return [...value].length > MAX_INSTRUCTION ? 'long' : null
})

async function submit(): Promise<void> {
  tried.value = true
  created.value = ''
  if (busy.value || !props.hasRepository || problem.value !== null) return
  busy.value = true
  try {
    const result = await api.changePipelines(text.value.trim())
    created.value = result.work_item_id
    text.value = ''
    tried.value = false
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="card stack" :aria-labelledby="'pipeline-change-title'" data-test="pipeline-change">
    <h2 id="pipeline-change-title">{{ t('pipelines.change.title') }}</h2>
    <p class="muted">{{ t('pipelines.change.help') }}</p>
    <p v-if="!hasRepository" class="muted" data-test="change-no-repository">{{ t('pipelines.change.noRepository') }}</p>
    <form class="stack" novalidate @submit.prevent="submit">
      <div class="field">
        <label for="pipeline-change-text">{{ t('pipelines.change.label') }}</label>
        <textarea
          id="pipeline-change-text"
          v-model="text"
          rows="5"
          :placeholder="t('pipelines.change.placeholder')"
          :disabled="!hasRepository"
          :aria-invalid="tried && problem !== null"
          data-test="change-text"
        />
        <span v-if="tried && problem === 'empty'" class="form-error" role="alert">{{ t('pipelines.change.empty') }}</span>
        <span v-if="tried && problem === 'long'" class="form-error" role="alert">{{
          t('pipelines.change.long', { max: MAX_INSTRUCTION })
        }}</span>
      </div>
      <div>
        <button type="submit" class="btn primary" :disabled="busy || !hasRepository" data-test="change-submit">
          {{ t('pipelines.change.submit') }}
        </button>
      </div>
    </form>
    <p v-if="created" class="stack tight" role="status" data-test="change-created">
      {{ t('pipelines.change.created') }}
      <RouterLink :to="lp(`/work/${created}`)" data-test="change-created-link">{{ t('pipelines.change.open') }}</RouterLink>
    </p>
  </section>
</template>
