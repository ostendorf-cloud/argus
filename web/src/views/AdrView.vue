<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/client'
import type { ADR, ADRProposal, Repository } from '../api/types'
import AdrForm from '../components/AdrForm.vue'
import MarkdownText from '../components/MarkdownText.vue'
import PageHeader from '../components/PageHeader.vue'
import SkeletonList from '../components/SkeletonList.vue'
import { lp, t } from '../i18n'
import { adrNumber, adrStatusText, adrTone, MAX_ADR_TITLE } from '../lib/adr'
import { formatDateTime } from '../lib/format'
import { usePolling } from '../lib/poll'
import { reportError } from '../state'

// One architecture decision record. A proposed record can change its text and be accepted
// or rejected. An accepted record keeps its decision text: a new record replaces it. Only
// the title may be fixed.
const props = defineProps<{ id: string }>()
const router = useRouter()

const adr = ref<ADR | null>(null)
const repositories = ref<Repository[]>([])
const busy = ref(false)
const mode = ref<'' | 'edit' | 'supersede'>('')
const titleDraft = ref('')
const fixingTitle = ref(false)

async function load(): Promise<void> {
  try {
    const [found, repos] = await Promise.all([api.adr(props.id), api.repositories()])
    // A form that is open keeps its own copy of the text, so a refresh does not touch it.
    adr.value = found
    repositories.value = repos
  } catch (cause) {
    reportError(cause)
  }
}

usePolling(load)
watch(
  () => props.id,
  () => {
    adr.value = null
    mode.value = ''
    void load()
  },
)

const heading = computed(() => (adr.value ? `${adrNumber(adr.value.number)} ${adr.value.title}` : t('nav.adr')))
const scope = computed(() => (adr.value?.scope === 'global' ? t('adr.scope.global') : (adr.value?.repository_name ?? '')))
const proposed = computed(() => adr.value?.status === 'proposed')
const accepted = computed(() => adr.value?.status === 'accepted')
const sections = computed(() => {
  const a = adr.value
  if (!a) return []
  return [
    { key: 'context', label: t('adr.context'), text: a.context },
    { key: 'decision', label: t('adr.decision'), text: a.decision },
    { key: 'consequences', label: t('adr.consequences'), text: a.consequences },
  ].filter((section) => section.text.trim() !== '')
})

const editInitial = computed<ADRProposal>(() => ({
  title: adr.value?.title ?? '',
  context: adr.value?.context ?? '',
  decision: adr.value?.decision ?? '',
  consequences: adr.value?.consequences ?? '',
}))

async function run(action: () => Promise<ADR>): Promise<void> {
  if (busy.value) return
  busy.value = true
  try {
    adr.value = await action()
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}

const accept = (): Promise<void> => run(() => api.acceptAdr(props.id))
const reject = (): Promise<void> => run(() => api.rejectAdr(props.id))

function startTitle(): void {
  titleDraft.value = adr.value?.title ?? ''
  fixingTitle.value = true
}

async function saveTitle(): Promise<void> {
  const title = titleDraft.value.trim()
  if (title === '' || title === adr.value?.title) {
    fixingTitle.value = false
    return
  }
  await run(() => api.patchAdr(props.id, { title }))
  fixingTitle.value = false
}

function onEdited(saved: ADR): void {
  adr.value = saved
  mode.value = ''
}

function onSuperseded(saved: ADR): void {
  mode.value = ''
  void router.push(lp(`/decisions/adrs/${saved.id}`))
}
</script>

<template>
  <PageHeader :title="heading" keep-title width="narrow">
    <template #above>
      <RouterLink class="muted small" :to="lp('/decisions?tab=adrs')">{{ t('adr.back') }}</RouterLink>
    </template>
  </PageHeader>

  <div class="page narrow">
    <SkeletonList v-if="adr === null" :rows="4" :label="t('decisions.loading')" />

    <article v-else class="card stack" data-test="adr-detail">
      <div class="row meta">
        <span class="badge" :class="adrTone(adr.status)" data-test="adr-status">{{ adrStatusText(adr.status) }}</span>
        <span>{{ scope }}</span>
        <span class="muted">{{ t('adr.createdAt', { time: formatDateTime(adr.created_at) }) }}</span>
      </div>

      <p v-if="adr.supersedes_id" class="small">
        {{ t('adr.supersedes') }}:
        <RouterLink :to="lp(`/decisions/adrs/${adr.supersedes_id}`)">{{ t('adr.openRecord') }}</RouterLink>
      </p>
      <p v-if="adr.superseded_by_id" class="small" data-test="adr-superseded-by">
        {{ t('adr.supersededBy') }}:
        <RouterLink :to="lp(`/decisions/adrs/${adr.superseded_by_id}`)">{{ t('adr.openRecord') }}</RouterLink>
      </p>
      <p v-if="adr.work_item_id" class="small">
        {{ t('adr.source') }}:
        <span v-if="adr.work_item_deleted" class="muted" data-test="adr-source-deleted">{{ t('adr.sourceDeleted') }}</span>
        <RouterLink v-else :to="lp(`/work/${adr.work_item_id}`)">{{ adr.work_item_title || t('nav.workItem') }}</RouterLink>
        <template v-if="adr.decision_id">
          ·
          <RouterLink :to="lp('/decisions')">{{ t('adr.sourceDecision') }}</RouterLink>
        </template>
      </p>

      <AdrForm
        v-if="mode === 'edit'"
        mode="edit"
        :repositories="repositories"
        :initial="editInitial"
        :repository-id="adr.repository_id"
        :adr-id="adr.id"
        id-prefix="adr-edit"
        @saved="onEdited"
        @cancel="mode = ''"
      />
      <AdrForm
        v-else-if="mode === 'supersede'"
        mode="supersede"
        :repositories="repositories"
        :initial="editInitial"
        :repository-id="adr.repository_id"
        :supersedes-id="adr.id"
        lock-scope
        id-prefix="adr-supersede"
        @saved="onSuperseded"
        @cancel="mode = ''"
      />
      <template v-else>
        <section v-for="section in sections" :key="section.key" class="stack tight" :data-test="`adr-${section.key}`">
          <h2>{{ section.label }}</h2>
          <MarkdownText :source="section.text" />
        </section>

        <div class="row actions">
          <template v-if="proposed">
            <button type="button" class="btn primary" data-test="adr-accept" :disabled="busy" @click="accept">
              {{ t('adr.accept') }}
            </button>
            <button type="button" class="btn" data-test="adr-reject" :disabled="busy" @click="reject">
              {{ t('adr.reject') }}
            </button>
            <button type="button" class="btn" data-test="adr-edit" :disabled="busy" @click="mode = 'edit'">
              {{ t('adr.edit') }}
            </button>
          </template>
          <button v-if="accepted" type="button" class="btn" data-test="adr-supersede" :disabled="busy" @click="mode = 'supersede'">
            {{ t('adr.supersede') }}
          </button>
          <button v-if="!fixingTitle" type="button" class="btn" data-test="adr-fix-title" :disabled="busy" @click="startTitle">
            {{ t('adr.fixTitle') }}
          </button>
        </div>
        <p v-if="accepted" class="muted small">{{ t('adr.lockedHint') }}</p>

        <form v-if="fixingTitle" class="stack" @submit.prevent="saveTitle">
          <div class="field">
            <label for="adr-title-fix">{{ t('adr.title') }}</label>
            <input id="adr-title-fix" v-model="titleDraft" type="text" :maxlength="MAX_ADR_TITLE" autocomplete="off" />
          </div>
          <div class="row">
            <button type="submit" class="btn primary" data-test="adr-title-save" :disabled="busy">{{ t('action.save') }}</button>
            <button type="button" class="btn" :disabled="busy" @click="fixingTitle = false">{{ t('action.cancel') }}</button>
          </div>
        </form>
      </template>

      <section v-if="adr.events && adr.events.length > 0" class="stack tight">
        <h2>{{ t('adr.history') }}</h2>
        <ol class="history" data-test="adr-history">
          <li v-for="(event, index) in adr.events" :key="index">
            <time :datetime="event.at">{{ formatDateTime(event.at) }}</time>
            {{ adrStatusText(event.status) }}
          </li>
        </ol>
      </section>
    </article>
  </div>
</template>

<style scoped>
.meta {
  gap: var(--s3);
}

.tight {
  gap: var(--s2);
}

.actions {
  flex-wrap: wrap;
}

.history {
  margin: 0;
  padding-left: 1.3em;
}
</style>
