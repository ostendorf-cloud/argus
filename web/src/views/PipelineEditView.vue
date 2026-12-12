<script setup lang="ts">
// The editor of a pipeline. It is a form, not a text box: the fixed steps stay, their order is
// kept valid, and the server checks every change with the rules of a file of the repository.
// The preview is the exact text that a save attaches to the work item, rendered by the server.
// Argus never writes to the configuration repository: a save makes a work item, a session on a
// device of the owner adds the file and opens a pull request.
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { api, ApiError } from '../api/client'
import type { FileDiff, PipelinePreview, PipelineSource, PipelineStep } from '../api/types'
import AppIcon from '../components/AppIcon.vue'
import ConfigFileDiff from '../components/ConfigFileDiff.vue'
import EmptyState from '../components/EmptyState.vue'
import PageHeader from '../components/PageHeader.vue'
import PipelineStepForm from '../components/PipelineStepForm.vue'
import SkeletonList from '../components/SkeletonList.vue'
import TabBar from '../components/TabBar.vue'
import { lp, t, type MessageKey } from '../i18n'
import {
  canMove,
  newOwnStep,
  newReworkStep,
  ownInsertIndex,
  problemsByField,
  removable,
  switchKind,
  templateSteps,
  toEdit,
  toForm,
  type EditForm,
  type PipelineKind,
} from '../lib/pipelineEdit'
import { reportError } from '../state'

const props = defineProps<{ name?: string }>()

const isNew = computed(() => !props.name)

const form = ref<EditForm | null>(null)
const source = ref<PipelineSource | null>(null)
/** The version of the file the form started from. A save sends it back. */
const base = ref('')
const repository = ref('')
/** The names of the pipelines that the active version defines as files, for a new pipeline. */
const taken = ref<string[]>([])
const missing = ref(false)

const preview = ref<PipelinePreview | null>(null)
const busy = ref(false)
const tried = ref(false)
const created = ref('')
const conflict = ref(false)
const tab = ref('file')

async function load(): Promise<void> {
  try {
    conflict.value = false
    if (props.name) {
      const loaded = await api.pipelineSource(props.name)
      source.value = loaded
      base.value = loaded.base
      repository.value = loaded.config_repository
      form.value = toForm(loaded.pipeline)
    } else {
      const list = await api.pipelines()
      repository.value = list.config_repository
      taken.value = list.pipelines.filter((p) => !p.built_in).map((p) => p.name)
      base.value = ''
      form.value = { name: '', kind: 'development', description: '', steps: templateSteps('development') }
    }
  } catch (cause) {
    if (cause instanceof ApiError && cause.status === 404) {
      missing.value = true
      return
    }
    reportError(cause)
  }
}

onMounted(() => void load())

// The preview follows the form. A slow answer for an older form is dropped.
let timer: ReturnType<typeof setTimeout> | undefined
let sequence = 0

async function runPreview(): Promise<void> {
  if (!form.value) return
  const mine = ++sequence
  try {
    const out = await api.previewPipeline(toEdit(form.value, base.value))
    if (mine === sequence) preview.value = out
  } catch (cause) {
    if (mine === sequence) reportError(cause)
  }
}

watch(
  form,
  () => {
    clearTimeout(timer)
    timer = setTimeout(() => void runPreview(), preview.value === null ? 0 : 300)
  },
  { deep: true },
)
onBeforeUnmount(() => clearTimeout(timer))

const problems = computed(() => problemsByField(preview.value?.problems ?? null))
const hasProblems = computed(() => (preview.value?.problems ?? []).length > 0)

/** A new pipeline shows no problem about an empty name or description before the owner tried to save. */
function shown(field: string): string[] {
  const list = problems.value.get(field) ?? []
  if (isNew.value && !tried.value) {
    if (field === 'name' && form.value?.name.trim() === '') return []
    if (field === 'description' && form.value?.description.trim() === '') return []
  }
  return list
}

const nameProblems = computed(() => {
  const own = shown('name')
  const name = form.value?.name.trim() ?? ''
  if (!isNew.value || name === '') return own
  if (name === 'new') return [t('pipelines.editor.nameReserved'), ...own]
  if (taken.value.includes(name)) return [t('pipelines.editor.nameTaken'), ...own]
  return own
})

/** The problems of the whole definition and of steps that the form does not show, such as a missing step. */
const generalProblems = computed(() => {
  const out: string[] = []
  for (const [field, messages] of problems.value) {
    if (field === '' || field === 'steps' || field === 'version') out.push(...messages)
  }
  return out
})

function stepProblems(index: number): Map<string, string[]> {
  const out = new Map<string, string[]>()
  const prefix = `steps[${index}]`
  for (const [field, messages] of problems.value) {
    if (field === prefix) out.set('', messages)
    else if (field.startsWith(`${prefix}.`)) out.set(field.slice(prefix.length + 1), messages)
  }
  return out
}

function patchStep(index: number, patch: Partial<PipelineStep>): void {
  const current = form.value?.steps[index]
  if (current) Object.assign(current, patch)
}

function move(index: number, delta: -1 | 1): void {
  const steps = form.value?.steps
  const other = steps?.[index + delta]
  const moved = steps?.[index]
  if (!steps || !other || !moved) return
  steps[index] = other
  steps[index + delta] = moved
}

function removeStep(index: number): void {
  form.value?.steps.splice(index, 1)
}

function addOwn(): void {
  const f = form.value
  if (f) f.steps.splice(ownInsertIndex(f.kind, f.steps), 0, newOwnStep(f.steps))
}

function addRework(): void {
  const f = form.value
  if (f) f.steps.splice(ownInsertIndex(f.kind, f.steps), 0, newReworkStep(f.steps))
}

function setKind(event: Event): void {
  const f = form.value
  const kind = (event.target as HTMLSelectElement).value as PipelineKind
  if (f && kind !== f.kind) {
    f.kind = kind
    f.steps = switchKind(kind, f.steps)
  }
}

const hasRework = computed(() => form.value?.steps.some((s) => s.kind === 'rework') ?? false)

const text = computed(() => preview.value?.text ?? '')
const diffFile = computed<FileDiff | null>(() => {
  const before = source.value?.text ?? ''
  if (before === '' || text.value === '') return null
  return { path: source.value?.pipeline.path ?? '', status: 'changed', old: before, new: text.value, omitted: false, binary: false }
})
const unchanged = computed(() => diffFile.value !== null && text.value === source.value?.text)
const tabs = computed(() => [
  { id: 'file', label: t('pipelines.editor.tabFile') },
  ...(diffFile.value ? [{ id: 'changes', label: t('pipelines.editor.tabChanges') }] : []),
])
watch(diffFile, (value) => {
  if (value === null) tab.value = 'file'
})

const noRepository = computed(() => form.value !== null && repository.value === '')
const locked = computed(() => busy.value || created.value !== '')

async function save(): Promise<void> {
  const f = form.value
  tried.value = true
  if (!f || busy.value || created.value !== '' || noRepository.value) return
  if (preview.value === null || hasProblems.value || unchanged.value || nameProblems.value.length > 0) {
    // The marked fields show their message. The focus goes to the first one, so the owner starts there.
    await nextTick()
    document.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus()
    return
  }
  busy.value = true
  try {
    created.value = (await api.savePipeline(toEdit(f, base.value))).work_item_id
  } catch (cause) {
    reportError(cause)
    await checkBase(cause)
  } finally {
    busy.value = false
  }
}

/** After a 409: find out whether the active file moved on, so the editor can offer to load it again. */
async function checkBase(cause: unknown): Promise<void> {
  if (!(cause instanceof ApiError) || cause.status !== 409 || !props.name) return
  try {
    const now = await api.pipelineSource(props.name)
    if (now.base !== base.value) conflict.value = true
  } catch {
    // The error above says what went wrong. The check is only a hint.
  }
}

async function reload(): Promise<void> {
  preview.value = null
  tried.value = false
  await load()
}

function kindLabel(kind: string): string {
  return t(`pipelines.kind.${kind}` as MessageKey)
}
</script>

<template>
  <PageHeader
    :title="isNew ? t('pipelines.editor.newTitle') : t('pipelines.editor.editTitle', { name: props.name ?? '' })"
    keep-title
    width="wide"
  >
    <template #above>
      <RouterLink
        class="back"
        :to="isNew ? lp('/pipelines') : lp(`/pipelines/${encodeURIComponent(props.name ?? '')}`)"
        data-test="editor-back"
      >
        <AppIcon name="back" :size="16" />
        {{ isNew ? t('pipelines.back') : t('pipelines.editor.backToPipeline') }}
      </RouterLink>
    </template>
  </PageHeader>

  <div class="page wide stack">
    <EmptyState v-if="missing" icon="pipeline" :title="t('pipelines.notFound')">
      <RouterLink class="btn" :to="lp('/pipelines')">{{ t('pipelines.back') }}</RouterLink>
    </EmptyState>
    <SkeletonList v-else-if="form === null" :rows="3" :label="t('pipelines.loading')" />

    <template v-else>
      <p class="muted" data-test="editor-takes-effect">{{ t('pipelines.takesEffect') }}</p>
      <p v-if="source?.pipeline.built_in" class="notice" data-test="editor-built-in">
        {{ t('pipelines.editor.builtIn', { path: `pipeline/${source.pipeline.name}.yaml` }) }}
      </p>
      <p v-if="noRepository" class="notice" role="alert" data-test="editor-no-repository">{{ t('pipelines.editor.noRepository') }}</p>
      <p v-if="source?.newer_than_active" class="notice" data-test="editor-newer-version">{{ t('pipelines.editor.newerVersion') }}</p>
      <p v-if="source?.open_work_item_id && created === ''" class="notice" data-test="editor-open-change">
        {{ t('pipelines.openChange') }}
        <RouterLink :to="lp(`/work/${source.open_work_item_id}`)">{{ t('pipelines.change.open') }}</RouterLink>
      </p>
      <div v-if="conflict" class="notice stack tight" role="alert" data-test="editor-conflict">
        <p>{{ t('pipelines.editor.conflict') }}</p>
        <p class="muted small">{{ t('pipelines.editor.reloadHelp') }}</p>
        <div>
          <button type="button" class="btn" data-test="editor-reload" @click="reload">{{ t('pipelines.editor.reload') }}</button>
        </div>
      </div>
      <p v-if="created" class="notice stack tight" role="status" data-test="editor-saved">
        {{ t('pipelines.editor.saved', { repository }) }}
        <RouterLink :to="lp(`/work/${created}`)" data-test="editor-saved-link">{{ t('pipelines.change.open') }}</RouterLink>
      </p>

      <div class="editor">
        <form class="stack" novalidate :aria-busy="busy" @submit.prevent="save">
          <fieldset class="card stack plain" :disabled="locked">
            <div class="field">
              <label for="pe-name">{{ t('pipelines.editor.nameLabel') }}</label>
              <input
                id="pe-name"
                v-model="form.name"
                type="text"
                :readonly="!isNew"
                :disabled="!isNew"
                autocapitalize="off"
                autocomplete="off"
                spellcheck="false"
                maxlength="40"
                :aria-invalid="nameProblems.length > 0 ? 'true' : 'false'"
                data-test="editor-name"
              />
              <span class="hint">{{ t('pipelines.editor.nameHelp') }}</span>
              <span v-for="message in nameProblems" :key="message" class="form-error" role="alert" data-test="edit-error">{{ message }}</span>
            </div>
            <div class="field">
              <label for="pe-kind">{{ t('pipelines.editor.kindLabel') }}</label>
              <select id="pe-kind" :value="form.kind" data-test="editor-kind" @change="setKind">
                <option value="development">{{ kindLabel('development') }}</option>
                <option value="refinement">{{ kindLabel('refinement') }}</option>
              </select>
              <span class="hint">{{ t('pipelines.editor.kindHelp') }}</span>
              <span v-for="message in shown('kind')" :key="message" class="form-error" role="alert" data-test="edit-error">{{ message }}</span>
            </div>
            <div class="field">
              <label for="pe-description">{{ t('pipelines.editor.descriptionLabel') }}</label>
              <input
                id="pe-description"
                v-model="form.description"
                type="text"
                :aria-invalid="shown('description').length > 0 ? 'true' : 'false'"
                data-test="editor-description"
              />
              <span class="hint">{{ t('pipelines.editor.descriptionHelp') }}</span>
              <span v-for="message in shown('description')" :key="message" class="form-error" role="alert" data-test="edit-error">{{
                message
              }}</span>
            </div>
          </fieldset>

          <section class="stack" aria-labelledby="pe-steps">
            <h2 id="pe-steps" class="section-title">{{ t('pipelines.editor.stepsTitle') }}</h2>
            <p class="muted">{{ t('pipelines.editor.stepsHelp') }}</p>
            <span v-for="message in generalProblems" :key="message" class="form-error" role="alert" data-test="edit-error">{{ message }}</span>
            <PipelineStepForm
              v-for="(step, index) in form.steps"
              :key="step.key"
              :step="step"
              :field-key="step.key"
              :index="index"
              :pipeline-kind="form.kind"
              :can-up="canMove(form.kind, form.steps, index, -1)"
              :can-down="canMove(form.kind, form.steps, index, 1)"
              :can-remove="removable(form.kind, step)"
              :problems="stepProblems(index)"
              :disabled="locked"
              @change="patchStep(index, $event)"
              @up="move(index, -1)"
              @down="move(index, 1)"
              @remove="removeStep(index)"
            />
            <div class="btn-group">
              <button type="button" class="btn" :disabled="locked" data-test="editor-add-own" @click="addOwn">
                <AppIcon name="plus" :size="16" />
                {{ t('pipelines.editor.addOwn') }}
              </button>
              <button
                v-if="form.kind === 'development' && !hasRework"
                type="button"
                class="btn"
                :disabled="locked"
                data-test="editor-add-rework"
                @click="addRework"
              >
                <AppIcon name="plus" :size="16" />
                {{ t('pipelines.editor.addRework') }}
              </button>
            </div>
          </section>

          <div class="stack tight">
            <p v-if="tried && hasProblems" class="form-error" role="alert" data-test="editor-fix">{{ t('pipelines.editor.fixProblems') }}</p>
            <p v-if="unchanged" class="muted" data-test="editor-unchanged">{{ t('pipelines.editor.unchanged') }}</p>
            <div>
              <button type="submit" class="btn primary" :disabled="locked || noRepository || unchanged" data-test="editor-save">
                {{ t('pipelines.editor.save') }}
              </button>
            </div>
          </div>
        </form>

        <aside class="stack preview" :aria-label="t('pipelines.editor.previewTitle')" data-test="editor-preview">
          <h2 class="section-title">{{ t('pipelines.editor.previewTitle') }}</h2>
          <p class="muted small">{{ t('pipelines.editor.previewHelp') }}</p>
          <TabBar v-if="diffFile" v-model="tab" :tabs="tabs" :label="t('pipelines.editor.previewTitle')" id-prefix="pe" />
          <div
            v-if="tab === 'changes' && diffFile"
            id="pe-panel-changes"
            role="tabpanel"
            aria-labelledby="pe-tab-changes"
            data-test="editor-diff"
          >
            <ConfigFileDiff :file="diffFile" />
          </div>
          <div v-else id="pe-panel-file" :role="diffFile ? 'tabpanel' : undefined" :aria-labelledby="diffFile ? 'pe-tab-file' : undefined">
            <pre v-if="text !== ''" class="codeblock yaml" tabindex="0" :aria-label="t('pipelines.editor.previewLabel')" data-test="editor-yaml">{{
              text
            }}</pre>
            <p v-else class="muted" data-test="editor-yaml-empty">{{ t('pipelines.editor.previewEmpty') }}</p>
            <p v-if="source && !source.pipeline.built_in && source.text === ''" class="muted small">{{ t('pipelines.editor.noActiveFile') }}</p>
          </div>
        </aside>
      </div>
    </template>
  </div>
</template>

<style scoped>
.back {
  display: inline-flex;
  align-items: center;
  gap: var(--s1);
  font-size: 0.9rem;
}

.notice {
  border-left: 3px solid var(--accent);
  padding-left: var(--s3);
}

.editor {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: var(--s5);
  align-items: start;
}

@media (min-width: 70rem) {
  .editor {
    grid-template-columns: minmax(0, 3fr) minmax(0, 2fr);
  }

  .preview {
    position: sticky;
    top: var(--s4);
  }
}

.plain {
  margin: 0;
  border: 1px solid var(--border);
  min-width: 0;
}

.yaml {
  max-height: 70vh;
  overflow: auto;
  font-family: var(--mono);
  font-size: 0.85rem;
}
</style>
