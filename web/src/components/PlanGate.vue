<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '../api/client'
import type { Plan, PlanApproval, Slice, WorkItemDetail } from '../api/types'
import { t, tn } from '../i18n'
import { branchName, commitTypes } from '../lib/branch'
import { diffLines, diffStats, foldDiff } from '../lib/diff'
import { formatInt, splitLines } from '../lib/format'
import { reportError } from '../state'
import DictateButton from './DictateButton.vue'
import MarkdownText from './MarkdownText.vue'

// The plan of a work item: the latest round, and at the gate the three decisions of the
// owner. The decision on a concept change stands apart from the decision on the slices.
const props = defineProps<{ item: WorkItemDetail }>()
const emit = defineEmits<{ changed: [] }>()

const plan = computed(() => props.item.plan)
const atGate = computed(() => props.item.card_reason === 'plan_gate' && plan.value?.state === 'proposed')
const atLimit = computed(() => props.item.plan_rounds >= props.item.limits.max_plan_rounds)
const conceptProposed = computed(
  () => plan.value?.concept_state === 'proposed' && plan.value.concept_change !== undefined,
)

const busy = ref(false)

// ---- slices -------------------------------------------------------------------------

interface DraftSlice {
  key: string
  type: string
  branch: string
  title: string
  summary: string
  description: string
  acceptance: string
  planned: string
  generated: string
  lines: number | ''
  depends: string[]
}

const editing = ref(false)
const draft = reactive<{ text: string; slices: DraftSlice[] }>({ text: '', slices: [] })

function toDraft(slice: Slice): DraftSlice {
  return {
    key: slice.key,
    type: slice.type,
    branch: slice.branch,
    title: slice.title,
    summary: slice.summary ?? '',
    description: slice.description,
    acceptance: slice.acceptance.join('\n'),
    planned: slice.planned_paths.join('\n'),
    generated: slice.generated_paths.join('\n'),
    lines: slice.estimated_lines,
    depends: [...slice.depends_on],
  }
}

function startEdit(): void {
  if (!plan.value) return
  draft.text = plan.value.plan
  draft.slices = plan.value.slices.map(toDraft)
  editing.value = true
}

function toPlan(): Plan {
  const keys = new Set(draft.slices.map((slice) => slice.key))
  return {
    plan: draft.text,
    slices: draft.slices.map((slice) => ({
      key: slice.key,
      type: slice.type,
      branch: slice.branch.trim(),
      title: slice.title.trim(),
      // An empty summary is left out: the server refuses a blank one.
      ...(slice.summary.trim() === '' ? {} : { summary: slice.summary.trim() }),
      description: slice.description,
      acceptance: splitLines(slice.acceptance),
      depends_on: slice.depends.filter((key) => keys.has(key) && key !== slice.key),
      estimated_lines: Number(slice.lines) || 0,
      planned_paths: splitLines(slice.planned),
      generated_paths: splitLines(slice.generated),
    })),
  }
}

function addSlice(): void {
  let n = draft.slices.length + 1
  while (draft.slices.some((slice) => slice.key === `slice-${n}`)) n++
  draft.slices.push({
    key: `slice-${n}`,
    type: 'feat',
    branch: '',
    title: '',
    summary: '',
    description: '',
    acceptance: '',
    planned: '',
    generated: '',
    lines: 100,
    depends: [],
  })
}

function removeSlice(key: string): void {
  draft.slices = draft.slices.filter((slice) => slice.key !== key)
  for (const slice of draft.slices) slice.depends = slice.depends.filter((other) => other !== key)
}

function toggleDependency(slice: DraftSlice, key: string, on: boolean): void {
  slice.depends = on ? [...slice.depends.filter((other) => other !== key), key] : slice.depends.filter((other) => other !== key)
}

// ---- concept change -----------------------------------------------------------------

// The concept as it is now. The proposal is read against it, so an edit by someone else
// shows in the diff.
const current = ref<string | null>(null)

watch(
  () => [props.item.repository_id, plan.value?.round, plan.value?.concept_state] as const,
  async ([repository, , state]) => {
    current.value = null
    if (state !== 'proposed') return
    try {
      current.value = (await api.concept(repository)).text
    } catch (cause) {
      reportError(cause)
    }
  },
  { immediate: true },
)

type Choice = '' | 'accept' | 'edit' | 'reject'
const choice = ref<Choice>('')
const conceptDraft = ref('')

watch(
  () => plan.value?.round,
  () => {
    choice.value = ''
    conceptDraft.value = plan.value?.concept_change?.text ?? ''
    editing.value = false
  },
  { immediate: true },
)

const proposedText = computed(() => {
  if (choice.value === 'edit') return conceptDraft.value
  return plan.value?.concept_change?.text ?? ''
})

const diff = computed(() => (current.value === null ? [] : diffLines(current.value, proposedText.value)))
const diffRows = computed(() => foldDiff(diff.value))
const stats = computed(() => diffStats(diff.value))

const marks = { added: '+', removed: '-', same: ' ' } as const
const markLabels = {
  added: 'plan.concept.lineAdded',
  removed: 'plan.concept.lineRemoved',
  same: 'plan.concept.lineSame',
} as const

function pick(next: Choice): void {
  choice.value = next
  if (next === 'edit' && conceptDraft.value === '') conceptDraft.value = plan.value?.concept_change?.text ?? ''
}

// ---- decisions ----------------------------------------------------------------------

const stale = computed(() => plan.value?.concept_stale === true)
const needsDecision = computed(() => conceptProposed.value && choice.value === '')
const staleAccept = computed(() => stale.value && (choice.value === 'accept' || choice.value === 'edit'))
const canApprove = computed(() => !busy.value && !needsDecision.value && !staleAccept.value)

async function approve(): Promise<void> {
  const info = plan.value
  if (!info || !canApprove.value) return
  const body: PlanApproval = { round: info.round }
  if (editing.value) body.plan = toPlan()
  if (conceptProposed.value) {
    body.concept = choice.value === 'reject' ? 'reject' : 'accept'
    if (choice.value === 'edit') body.concept_text = conceptDraft.value
  }
  busy.value = true
  try {
    await api.approvePlan(props.item.id, body)
    editing.value = false
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
    emit('changed')
  }
}

const sendingBack = ref(false)
const comment = ref('')

async function sendBack(): Promise<void> {
  const info = plan.value
  if (!info || busy.value || atLimit.value || comment.value.trim() === '') return
  busy.value = true
  try {
    await api.rejectPlan(props.item.id, { round: info.round, comment: comment.value.trim() })
    comment.value = ''
    sendingBack.value = false
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
    emit('changed')
  }
}

const stateKey = computed(() => {
  switch (plan.value?.state) {
    case 'approved':
      return 'plan.stateApproved'
    case 'rejected':
      return 'plan.stateRejected'
    default:
      return 'plan.stateProposed'
  }
})

const stateTone = computed(() => {
  switch (plan.value?.state) {
    case 'approved':
      return 'good'
    case 'rejected':
      return 'neutral'
    default:
      return 'warn'
  }
})

function keyFor(index: number, name: string): string {
  return `plan-${name}-${index}`
}
</script>

<template>
  <section v-if="plan" class="card stack plan-gate" aria-labelledby="plan-gate-heading" data-test="plan-gate">
    <header class="row spread">
      <h2 id="plan-gate-heading">{{ t('plan.heading') }}</h2>
      <div class="row">
        <span class="badge" :class="stateTone">{{ t(stateKey) }}</span>
        <span class="muted small num">{{ t('plan.round', { round: plan.round, max: item.limits.max_plan_rounds }) }}</span>
        <span v-if="plan.edited" class="badge neutral">{{ t('plan.edited') }}</span>
      </div>
    </header>

    <div v-if="plan.summary" class="stack tight">
      <h3>{{ t('plan.summary') }}</h3>
      <p class="prewrap">{{ plan.summary }}</p>
    </div>

    <div v-if="!editing" class="stack tight">
      <h3>{{ t('plan.text') }}</h3>
      <MarkdownText :source="plan.plan" />
    </div>
    <div v-else class="field">
      <label for="plan-text">{{ t('plan.planText') }}</label>
      <textarea id="plan-text" v-model="draft.text" class="code" rows="8" :disabled="busy"></textarea>
    </div>

    <div class="stack tight">
      <h3>{{ t('plan.slices') }}</h3>
      <p class="muted small">{{ plan.slices.length === 1 ? t('plan.oneSlice') : t('plan.manySlices') }}</p>

      <!-- Read mode -->
      <template v-if="!editing">
        <article v-for="(slice, index) in plan.slices" :key="slice.key" class="slice stack tight">
          <header class="row spread">
            <h4>{{ index + 1 }}. {{ slice.title }}</h4>
            <span class="muted small num">{{ t('plan.size', { lines: formatInt(slice.estimated_lines) }) }}</span>
          </header>
          <p class="muted small">
            <code>{{ slice.key }}</code>
            ·
            {{ t('plan.branch') }}: <code data-test="slice-branch">{{ branchName(slice.type, slice.branch) }}</code>
            ·
            <template v-if="slice.depends_on.length > 0"
              >{{ t('plan.dependsOn') }}: <code>{{ slice.depends_on.join(', ') }}</code></template
            >
            <template v-else>{{ t('plan.noDependencies') }}</template>
          </p>
          <!-- The summary is for the owner. The rest becomes the pull request. -->
          <template v-if="slice.summary">
            <p class="prewrap" data-test="slice-summary">{{ slice.summary }}</p>
            <p class="muted small" data-test="slice-github-note">{{ t('plan.githubNote') }}</p>
          </template>
          <MarkdownText :source="slice.description" />
          <div class="stack tight">
            <h5>{{ t('plan.acceptance') }}</h5>
            <ul class="plain">
              <li v-for="(criterion, at) in slice.acceptance" :key="at" class="prewrap">{{ criterion }}</li>
            </ul>
          </div>
          <details>
            <summary>{{ t('plan.paths') }} ({{ slice.planned_paths.length }})</summary>
            <pre class="codeblock">{{ slice.planned_paths.join('\n') }}</pre>
            <template v-if="slice.generated_paths.length > 0">
              <h5>{{ t('plan.generatedPaths') }}</h5>
              <pre class="codeblock">{{ slice.generated_paths.join('\n') }}</pre>
            </template>
          </details>
        </article>
      </template>

      <!-- Edit mode -->
      <template v-else>
        <fieldset v-for="(slice, index) in draft.slices" :key="slice.key" class="slice stack" :disabled="busy">
          <legend>
            {{ t('plan.slice', { n: index + 1 }) }} <code>{{ slice.key }}</code>
          </legend>
          <div class="field">
            <label :for="keyFor(index, 'title')">{{ t('plan.sliceTitle') }}</label>
            <input :id="keyFor(index, 'title')" v-model="slice.title" type="text" />
          </div>
          <div class="form-grid">
            <div class="field">
              <label :for="keyFor(index, 'type')">{{ t('plan.sliceType') }}</label>
              <select :id="keyFor(index, 'type')" v-model="slice.type">
                <option v-for="type in commitTypes" :key="type" :value="type">{{ type }}</option>
              </select>
            </div>
            <div class="field">
              <label :for="keyFor(index, 'branch')">{{ t('plan.sliceBranch') }}</label>
              <input
                :id="keyFor(index, 'branch')"
                v-model="slice.branch"
                type="text"
                class="mono"
                autocomplete="off"
                spellcheck="false"
              />
              <span class="hint">{{ t('plan.sliceBranchHint', { name: branchName(slice.type, slice.branch.trim()) }) }}</span>
            </div>
          </div>
          <div class="field">
            <label :for="keyFor(index, 'summary')">{{ t('plan.sliceSummary') }}</label>
            <textarea :id="keyFor(index, 'summary')" v-model="slice.summary" rows="2" maxlength="300"></textarea>
            <span class="hint">{{ t('plan.sliceSummaryHint') }}</span>
          </div>
          <div class="field">
            <label :for="keyFor(index, 'description')">{{ t('plan.sliceDescription') }}</label>
            <textarea :id="keyFor(index, 'description')" v-model="slice.description" class="code" rows="5"></textarea>
          </div>
          <div class="field">
            <label :for="keyFor(index, 'acceptance')">{{ t('plan.sliceAcceptance') }}</label>
            <textarea :id="keyFor(index, 'acceptance')" v-model="slice.acceptance" class="code" rows="3"></textarea>
          </div>
          <div class="form-grid">
            <div class="field">
              <label :for="keyFor(index, 'planned')">{{ t('plan.slicePaths') }}</label>
              <textarea :id="keyFor(index, 'planned')" v-model="slice.planned" class="code" rows="3"></textarea>
            </div>
            <div class="field">
              <label :for="keyFor(index, 'generated')">{{ t('plan.sliceGenerated') }}</label>
              <textarea :id="keyFor(index, 'generated')" v-model="slice.generated" class="code" rows="3"></textarea>
            </div>
          </div>
          <div class="field">
            <label :for="keyFor(index, 'lines')">{{ t('plan.sliceLines') }}</label>
            <input :id="keyFor(index, 'lines')" v-model="slice.lines" type="number" min="1" step="1" inputmode="numeric" />
          </div>
          <div v-if="draft.slices.length > 1" class="field">
            <span class="label">{{ t('plan.dependsOn') }}</span>
            <div class="row">
              <template v-for="other in draft.slices" :key="other.key">
                <label v-if="other.key !== slice.key" class="check-label">
                  <input
                    type="checkbox"
                    :checked="slice.depends.includes(other.key)"
                    @change="toggleDependency(slice, other.key, ($event.target as HTMLInputElement).checked)"
                  />
                  <code>{{ other.key }}</code>
                </label>
              </template>
            </div>
          </div>
          <div>
            <button type="button" class="btn small danger" data-test="plan-remove-slice" @click="removeSlice(slice.key)">
              {{ t('plan.removeSlice', { key: slice.key }) }}
            </button>
          </div>
        </fieldset>
        <div>
          <button type="button" class="btn" data-test="plan-add-slice" :disabled="busy" @click="addSlice">
            {{ t('plan.addSlice') }}
          </button>
        </div>
      </template>
    </div>

    <!-- A concept change stands apart from the slices. -->
    <div v-if="plan.concept_change && plan.concept_state !== 'none'" class="stack concept" data-test="plan-concept">
      <h3>{{ t('plan.concept.heading') }}</h3>
      <p class="muted small">{{ t('plan.concept.hint') }}</p>
      <div class="stack tight">
        <h4>{{ t('plan.concept.reason') }}</h4>
        <p class="prewrap">{{ plan.concept_change.reason }}</p>
      </div>

      <p v-if="plan.concept_state === 'accepted'" class="badge good">{{ t('plan.concept.stateAccepted') }}</p>
      <p v-else-if="plan.concept_state === 'rejected'" class="badge neutral">{{ t('plan.concept.stateRejected') }}</p>

      <template v-if="conceptProposed">
        <p v-if="stale" class="stale" role="alert" data-test="plan-concept-stale">{{ t('plan.concept.stale') }}</p>

        <div v-if="current !== null" class="stack tight">
          <h4>{{ t('plan.concept.diff') }}</h4>
          <p class="muted small num">{{ t('plan.concept.stats', stats) }}</p>
          <ol class="diff mono" data-test="plan-concept-diff">
            <template v-for="(row, index) in diffRows" :key="index">
              <li v-if="row.kind === 'gap'" class="gap">{{ tn('count.unchangedLines', row.count) }}</li>
              <li v-else :class="row.kind">
                <span class="mark" aria-hidden="true">{{ marks[row.kind] }}</span>
                <span class="sr-only">{{ t(markLabels[row.kind]) }}: </span>
                <span class="line">{{ row.text === '' ? ' ' : row.text }}</span>
              </li>
            </template>
          </ol>
        </div>

        <div v-if="atGate" class="stack tight">
          <span class="label" id="plan-concept-decision">{{ t('plan.concept.decision') }}</span>
          <div class="segmented" role="group" aria-labelledby="plan-concept-decision">
            <button
              type="button"
              data-test="concept-accept"
              :aria-pressed="choice === 'accept'"
              :disabled="busy || stale"
              @click="pick('accept')"
            >
              {{ t('plan.concept.accept') }}
            </button>
            <button
              type="button"
              data-test="concept-edit"
              :aria-pressed="choice === 'edit'"
              :disabled="busy || stale"
              @click="pick('edit')"
            >
              {{ t('plan.concept.edit') }}
            </button>
            <button
              type="button"
              data-test="concept-reject"
              :aria-pressed="choice === 'reject'"
              :disabled="busy"
              @click="pick('reject')"
            >
              {{ t('plan.concept.reject') }}
            </button>
          </div>
          <div v-if="choice === 'edit'" class="field">
            <label for="plan-concept-text">{{ t('plan.concept.editLabel') }}</label>
            <textarea id="plan-concept-text" v-model="conceptDraft" class="code" rows="12" :disabled="busy"></textarea>
          </div>
          <p v-if="needsDecision" class="muted small">{{ t('plan.concept.needDecision') }}</p>
        </div>
      </template>
    </div>

    <p v-if="plan.state === 'rejected' && plan.comment" class="prewrap comment">{{ plan.comment }}</p>

    <div v-if="atGate" class="stack actions">
      <div class="row">
        <button type="button" class="btn primary" data-test="plan-approve" :disabled="!canApprove" @click="approve">
          {{ editing ? t('plan.approveEdited') : t('plan.approve') }}
        </button>
        <button
          v-if="!editing"
          type="button"
          class="btn"
          data-test="plan-edit"
          :disabled="busy"
          @click="startEdit"
        >
          {{ t('plan.edit') }}
        </button>
        <button v-else type="button" class="btn" data-test="plan-cancel-edit" :disabled="busy" @click="editing = false">
          {{ t('plan.cancelEdit') }}
        </button>
        <button
          type="button"
          class="btn"
          data-test="plan-send-back"
          :aria-expanded="sendingBack"
          :disabled="busy || atLimit"
          @click="sendingBack = !sendingBack"
        >
          {{ t('plan.sendBack') }}
        </button>
      </div>
      <p v-if="atLimit" class="muted small" data-test="plan-limit">
        {{ t('plan.roundLimit', { max: item.limits.max_plan_rounds }) }}
      </p>
      <form v-if="sendingBack && !atLimit" class="stack" @submit.prevent="sendBack">
        <div class="field">
          <label for="plan-comment">{{ t('plan.comment') }}</label>
          <textarea id="plan-comment" v-model="comment" rows="4" :disabled="busy"></textarea>
          <span class="hint">{{ t('plan.commentHint') }}</span>
          <DictateButton v-model="comment" :disabled="busy" quiet />
        </div>
        <div>
          <button type="submit" class="btn primary" data-test="plan-send" :disabled="busy || comment.trim() === ''">
            {{ t('plan.sendBack') }}
          </button>
        </div>
      </form>
    </div>
  </section>
</template>

<style scoped>
.tight {
  gap: var(--s2);
}

.slice {
  padding: var(--s4);
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-2);
  min-width: 0;
}

fieldset.slice legend {
  padding: 0 var(--s2);
  font-weight: 600;
}

.plain {
  margin: 0;
  padding-left: 1.3em;
}

.concept {
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}

.stale {
  padding: var(--s3) var(--s4);
  border-radius: var(--radius-sm);
  background: var(--warn-bg);
  color: var(--warn-text);
}

.comment {
  padding-left: var(--s3);
  border-left: 3px solid var(--border-strong);
}

.diff {
  list-style: none;
  margin: 0;
  padding: 0;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow-x: auto;
  font-size: 0.85rem;
  line-height: 1.5;
}

.diff li {
  display: flex;
  gap: var(--s2);
  padding: 0 var(--s3);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.diff .mark {
  flex: none;
  width: 1ch;
  font-weight: 700;
}

.diff .line {
  min-width: 0;
}

.diff .added {
  background: var(--good-bg);
  color: var(--good-text);
}

.diff .removed {
  background: var(--bad-bg);
  color: var(--bad-text);
  text-decoration: line-through;
  text-decoration-thickness: 1px;
}

.diff .gap {
  justify-content: center;
  background: var(--surface-2);
  color: var(--muted);
  font-style: italic;
}

.actions {
  padding-top: var(--s4);
  border-top: 1px solid var(--border);
}
</style>
