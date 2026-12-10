<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { api } from '../api/client'
import type {
  ADRChoice,
  ADRProposal,
  Plan,
  PlanApproval,
  SkillChoice,
  Slice,
  SliceReference,
  WorkItemDetail,
} from '../api/types'
import { t, tn } from '../i18n'
import { MAX_ADR_TITLE, proposalProblem, proposalStateText } from '../lib/adr'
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
  skills: string[]
  // The names of decision records. The owner does not edit them here, an edit keeps them.
  decisions: string[]
  // The reference repositories. The owner may remove one, the rest stays as the plan named it.
  references: SliceReference[]
}

// The development pipeline of each slice. With at most one pipeline there is nothing to choose,
// and the list is empty. The choice is kept apart from the draft, so it works in the read view too.
const pipelines = computed(() => plan.value?.pipelines ?? [])
const choosable = computed(() => atGate.value && pipelines.value.length > 1)
const defaultPipeline = computed(() => pipelines.value.find((choice) => choice.default)?.name ?? '')
const choices = reactive<Record<string, string>>({})

watch(
  plan,
  (info) => {
    for (const key of Object.keys(choices)) delete choices[key]
    for (const slice of info?.slices ?? []) choices[slice.key] = slice.pipeline || defaultPipeline.value
  },
  { immediate: true },
)

function pipelineDescription(name: string | undefined): string {
  return pipelines.value.find((choice) => choice.name === name)?.description ?? ''
}

// True when the owner chose another pipeline than the plan proposes.
const pipelineChanged = computed(() =>
  (plan.value?.slices ?? []).some(
    (slice) => (choices[slice.key] ?? '') !== (slice.pipeline || defaultPipeline.value),
  ),
)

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
    skills: [...(slice.skills ?? [])],
    decisions: [...(slice.decisions ?? [])],
    references: (slice.references ?? []).map((reference) => ({ ...reference })),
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
      // No names is left out, like an empty summary.
      ...(slice.skills.length === 0 ? {} : { skills: [...slice.skills] }),
      ...(slice.decisions.length === 0 ? {} : { decisions: [...slice.decisions] }),
      ...(slice.references.length === 0 ? {} : { references: slice.references.map((reference) => ({ ...reference })) }),
      ...(choosable.value && choices[slice.key] ? { pipeline: choices[slice.key] } : {}),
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
    skills: [],
    decisions: [],
    references: [],
  })
}

function removeSlice(key: string): void {
  draft.slices = draft.slices.filter((slice) => slice.key !== key)
  for (const slice of draft.slices) slice.depends = slice.depends.filter((other) => other !== key)
}

function toggleDependency(slice: DraftSlice, key: string, on: boolean): void {
  slice.depends = on ? [...slice.depends.filter((other) => other !== key), key] : slice.depends.filter((other) => other !== key)
}

function removeSkill(slice: DraftSlice, name: string): void {
  slice.skills = slice.skills.filter((other) => other !== name)
}

function removeReference(slice: DraftSlice, repository: string): void {
  slice.references = slice.references.filter((other) => other.repository !== repository)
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

// ---- ADR proposals ------------------------------------------------------------------

// Each proposal gets its own decision, apart from the slices and the concept change.
const adrProposals = computed(() => plan.value?.adrs ?? [])
const adrStates = computed(() => plan.value?.adr_states ?? [])
const adrsOpen = computed(
  () => atGate.value && adrProposals.value.length > 0 && adrStates.value.every((entry) => entry.state === 'proposed'),
)
// The proposals of the repository and the global ones are shown apart. An entry keeps the
// index into the proposals, which the decisions use.
const adrGroups = computed(() => {
  const entries = adrProposals.value.map((proposal, index) => ({ index, proposal }))
  return [
    { global: false, entries: entries.filter((entry) => entry.proposal.global !== true) },
    { global: true, entries: entries.filter((entry) => entry.proposal.global === true) },
  ].filter((group) => group.entries.length > 0)
})
const adrPicks = ref<Choice[]>([])
const adrDrafts = ref<ADRProposal[]>([])
// The slice whose pull request adds the file of each proposal.
const adrSlices = ref<string[]>([])

// The keys of the slices that the file can go to: those of the slice edit while it is open.
const sliceKeys = computed(() =>
  editing.value ? draft.slices.map((slice) => slice.key) : (plan.value?.slices ?? []).map((slice) => slice.key),
)

// The slice of a proposal that the plan names, or the first slice.
function defaultSlice(proposal: ADRProposal): string {
  const keys = (plan.value?.slices ?? []).map((slice) => slice.key)
  return proposal.slice && keys.includes(proposal.slice) ? proposal.slice : (keys[0] ?? '')
}

watch(
  () => [plan.value?.round, adrProposals.value.length] as const,
  () => {
    adrPicks.value = adrProposals.value.map(() => '')
    adrDrafts.value = adrProposals.value.map((proposal) => ({ ...proposal }))
    adrSlices.value = adrProposals.value.map(defaultSlice)
  },
  { immediate: true },
)

// A slice that the edit of the slices removed is replaced by the first one that is left.
watch(sliceKeys, (keys) => {
  adrSlices.value = adrSlices.value.map((key) => (keys.includes(key) ? key : (keys[0] ?? '')))
})

function pickAdr(index: number, next: Choice): void {
  adrPicks.value[index] = next
  const proposal = adrProposals.value[index]
  if (next === 'edit' && proposal && adrDrafts.value[index] === undefined) adrDrafts.value[index] = { ...proposal }
}

const needsAdrDecision = computed(() => adrsOpen.value && adrPicks.value.some((entry) => entry === ''))
const adrProblem = computed(() =>
  adrPicks.value.some((entry, index) => {
    const draft = adrDrafts.value[index]
    return entry === 'edit' && (draft === undefined || proposalProblem(draft) !== null)
  }),
)

function adrChoices(): ADRChoice[] {
  return adrProposals.value.map((_, index) => {
    const pick = adrPicks.value[index]
    const draft = adrDrafts.value[index]
    if (pick === 'reject') return { decision: 'reject' }
    const slice = adrSlices.value[index] ?? ''
    const original = adrProposals.value[index]
    const isGlobal = original?.global === true
    if (pick === 'edit' && draft) {
      return {
        decision: 'accept',
        proposal: {
          title: draft.title.trim(),
          context: draft.context.trim(),
          decision: draft.decision.trim(),
          consequences: draft.consequences.trim(),
          // A global record names no slice.
          ...(isGlobal ? { global: true } : { slice }),
        },
      }
    }
    // Another slice is no edit of the text, but it has to travel with the text.
    if (original && !isGlobal && slice !== defaultSlice(original)) {
      return { decision: 'accept', proposal: { title: original.title, context: original.context, decision: original.decision, consequences: original.consequences, slice } }
    }
    return { decision: 'accept' }
  })
}

// ---- global skill proposals ---------------------------------------------------------

// A global skill becomes a file in the configuration repository. Only its text can be edited.
const skillProposals = computed(() => plan.value?.global_skills ?? [])
const skillStates = computed(() => plan.value?.skill_states ?? [])
const skillsOpen = computed(
  () => atGate.value && skillProposals.value.length > 0 && skillStates.value.every((entry) => entry.state === 'proposed'),
)
const skillPicks = ref<Choice[]>([])
const skillDrafts = ref<string[]>([])

watch(
  () => [plan.value?.round, skillProposals.value.length] as const,
  () => {
    skillPicks.value = skillProposals.value.map(() => '')
    skillDrafts.value = skillProposals.value.map((proposal) => proposal.text)
  },
  { immediate: true },
)

const needsSkillDecision = computed(() => skillsOpen.value && skillPicks.value.some((entry) => entry === ''))
const skillProblem = computed(() =>
  skillPicks.value.some((entry, index) => entry === 'edit' && (skillDrafts.value[index] ?? '').trim() === ''),
)

function skillChoices(): SkillChoice[] {
  return skillProposals.value.map((original, index) => {
    if (skillPicks.value[index] === 'reject') return { decision: 'reject' }
    if (skillPicks.value[index] === 'edit') {
      // The description is read from the front matter of the edited text.
      return { decision: 'accept', proposal: { name: original.name, description: '', text: skillDrafts.value[index] ?? '' } }
    }
    return { decision: 'accept' }
  })
}

// ---- decisions ----------------------------------------------------------------------

const stale = computed(() => plan.value?.concept_stale === true)
const needsDecision = computed(() => conceptProposed.value && choice.value === '')
const staleAccept = computed(() => stale.value && (choice.value === 'accept' || choice.value === 'edit'))
const canApprove = computed(
  () =>
    !busy.value &&
    !needsDecision.value &&
    !staleAccept.value &&
    !needsAdrDecision.value &&
    !adrProblem.value &&
    !needsSkillDecision.value &&
    !skillProblem.value,
)

async function approve(): Promise<void> {
  const info = plan.value
  if (!info || !canApprove.value) return
  const body: PlanApproval = { round: info.round }
  if (editing.value) body.plan = toPlan()
  else if (choosable.value && pipelineChanged.value) {
    // Only the choice of a pipeline changed. The rest of the plan is sent as it was proposed.
    body.plan = { plan: info.plan, slices: info.slices.map((slice) => ({ ...slice, pipeline: choices[slice.key] })) }
  }
  if (conceptProposed.value) {
    body.concept = choice.value === 'reject' ? 'reject' : 'accept'
    if (choice.value === 'edit') body.concept_text = conceptDraft.value
  }
  if (adrsOpen.value) body.adrs = adrChoices()
  if (skillsOpen.value) body.skills = skillChoices()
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

    <div v-if="item.earlier_work?.length" class="stack tight" data-test="earlier-work">
      <h3>{{ t('plan.earlierWork') }}</h3>
      <p class="muted small">{{ t('plan.earlierWorkHint') }}</p>
      <ul class="plain">
        <li v-for="work in item.earlier_work" :key="work.id">
          <a :href="work.pr_url" target="_blank" rel="noopener noreferrer">{{ work.title }}</a>
          <span class="muted small"> · {{ work.repository_name }} #{{ work.pr_number }}</span>
          <p v-if="work.summary" class="muted small">{{ work.summary }}</p>
        </li>
      </ul>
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
          <div v-if="choosable" class="field" data-test="slice-pipeline">
            <label :for="`pipeline-${slice.key}`">{{ t('plan.pipeline') }}</label>
            <select :id="`pipeline-${slice.key}`" v-model="choices[slice.key]" :disabled="busy">
              <option v-for="choice in pipelines" :key="choice.name" :value="choice.name">{{ choice.name }}</option>
            </select>
            <p class="muted small prewrap" data-test="slice-pipeline-description">{{ pipelineDescription(choices[slice.key]) }}</p>
          </div>
          <p v-else-if="slice.pipeline && pipelines.length > 1" class="muted small" data-test="slice-pipeline-name">
            {{ t('plan.pipeline') }}: <code>{{ slice.pipeline }}</code>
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
          <div v-if="(slice.skills ?? []).length > 0" class="stack tight" data-test="slice-skills">
            <h5>{{ t('plan.slice.skills') }}</h5>
            <div class="row">
              <code v-for="name in slice.skills" :key="name" class="badge neutral">{{ name }}</code>
            </div>
          </div>
          <div v-if="(slice.references ?? []).length > 0" class="stack tight" data-test="slice-references">
            <h5>{{ t('plan.slice.references') }}</h5>
            <p v-for="reference in slice.references" :key="reference.repository">
              <code class="badge neutral">{{ reference.repository }}</code>
              <span class="muted small"> {{ reference.why }}</span>
            </p>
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
          <div v-if="choosable" class="field" data-test="slice-pipeline">
            <label :for="keyFor(index, 'pipeline')">{{ t('plan.pipeline') }}</label>
            <select :id="keyFor(index, 'pipeline')" v-model="choices[slice.key]">
              <option v-for="choice in pipelines" :key="choice.name" :value="choice.name">{{ choice.name }}</option>
            </select>
            <p class="muted small prewrap">{{ pipelineDescription(choices[slice.key]) }}</p>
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
          <div v-if="slice.skills.length > 0" class="field" data-test="plan-edit-skills">
            <span class="label">{{ t('plan.slice.skills') }}</span>
            <div class="row">
              <span v-for="name in slice.skills" :key="name" class="badge neutral">
                <code>{{ name }}</code>
                <button
                  type="button"
                  class="btn small"
                  data-test="plan-remove-skill"
                  :aria-label="t('plan.slice.removeSkill', { name })"
                  @click="removeSkill(slice, name)"
                >
                  ×
                </button>
              </span>
            </div>
            <span class="hint">{{ t('plan.slice.skillsHint') }}</span>
          </div>
          <div v-if="slice.references.length > 0" class="field" data-test="plan-edit-references">
            <span class="label">{{ t('plan.slice.references') }}</span>
            <div class="row">
              <span v-for="reference in slice.references" :key="reference.repository" class="badge neutral">
                <code>{{ reference.repository }}</code>
                <button
                  type="button"
                  class="btn small"
                  data-test="plan-remove-reference"
                  :aria-label="t('plan.slice.removeReference', { name: reference.repository })"
                  @click="removeReference(slice, reference.repository)"
                >
                  ×
                </button>
              </span>
            </div>
            <span class="hint">{{ t('plan.slice.referencesHint') }}</span>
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

    <!-- Proposed records stand apart from the slices and from the concept change. -->
    <!-- Global records are shown apart from the records of the repository. -->
    <div
      v-for="group in adrGroups"
      :key="group.global ? 'global' : 'repository'"
      class="stack concept"
      :data-test="group.global ? 'plan-adrs-global' : 'plan-adrs'"
    >
      <h3>{{ group.global ? t('plan.global.recordsHeading') : t('plan.adr.heading') }}</h3>
      <p v-if="group.global" class="muted small" data-test="plan-global-hint">{{ t('plan.global.hint') }}</p>
      <p v-else class="muted small">{{ t('plan.adr.hint') }}</p>
      <p v-if="!group.global && plan?.records_in_config" class="muted small" data-test="plan-adrs-in-config">{{ t('plan.adr.inConfigHint') }}</p>
      <p v-if="adrsOpen && needsAdrDecision" class="muted small">{{ t('plan.adr.needDecision') }}</p>
      <article v-for="{ index, proposal } in group.entries" :key="index" class="slice stack tight" data-test="plan-adr">
        <header class="row spread">
          <h4>
            {{ proposal.title }}
            <span v-if="group.global" class="badge active" data-test="global-badge">{{ t('plan.global.badge') }}</span>
          </h4>
          <span
            v-if="adrStates[index] && adrStates[index].state !== 'proposed'"
            class="badge"
            :class="adrStates[index].state === 'accepted' ? 'good' : 'neutral'"
          >
            {{ proposalStateText(adrStates[index].state) }}
          </span>
        </header>
        <template v-if="adrPicks[index] !== 'edit' || !adrsOpen">
          <div v-if="proposal.context" class="stack tight">
            <h5>{{ t('adr.context') }}</h5>
            <MarkdownText :source="proposal.context" />
          </div>
          <div class="stack tight">
            <h5>{{ t('adr.decision') }}</h5>
            <MarkdownText :source="proposal.decision" />
          </div>
          <div v-if="proposal.consequences" class="stack tight">
            <h5>{{ t('adr.consequences') }}</h5>
            <MarkdownText :source="proposal.consequences" />
          </div>
        </template>

        <template v-if="adrsOpen">
          <div class="segmented" role="group" :aria-label="t('plan.adr.decisionFor', { title: proposal.title })">
            <button type="button" data-test="adr-accept" :aria-pressed="adrPicks[index] === 'accept'" :disabled="busy" @click="pickAdr(index, 'accept')">
              {{ t('plan.adr.accept') }}
            </button>
            <button type="button" data-test="adr-edit" :aria-pressed="adrPicks[index] === 'edit'" :disabled="busy" @click="pickAdr(index, 'edit')">
              {{ t('plan.adr.edit') }}
            </button>
            <button type="button" data-test="adr-reject" :aria-pressed="adrPicks[index] === 'reject'" :disabled="busy" @click="pickAdr(index, 'reject')">
              {{ t('plan.adr.reject') }}
            </button>
          </div>
          <div v-if="adrPicks[index] !== 'reject' && sliceKeys.length > 1 && !plan?.records_in_config && !group.global" class="field">
            <label :for="`adr-${index}-slice`">{{ t('plan.record.slice') }}</label>
            <select :id="`adr-${index}-slice`" v-model="adrSlices[index]" data-test="adr-slice" :disabled="busy">
              <option v-for="key in sliceKeys" :key="key" :value="key">{{ key }}</option>
            </select>
            <span class="hint">{{ t('plan.record.sliceHint') }}</span>
          </div>
          <div v-if="adrPicks[index] === 'edit' && adrDrafts[index]" class="stack">
            <div class="field">
              <label :for="`adr-${index}-title`">{{ t('adr.title') }}</label>
              <input :id="`adr-${index}-title`" v-model="adrDrafts[index].title" type="text" :maxlength="MAX_ADR_TITLE" :disabled="busy" />
            </div>
            <div class="field">
              <label :for="`adr-${index}-context`">{{ t('adr.context') }}</label>
              <textarea :id="`adr-${index}-context`" v-model="adrDrafts[index].context" rows="3" :disabled="busy"></textarea>
            </div>
            <div class="field">
              <label :for="`adr-${index}-decision`">{{ t('adr.decision') }}</label>
              <textarea :id="`adr-${index}-decision`" v-model="adrDrafts[index].decision" rows="3" :disabled="busy"></textarea>
            </div>
            <div class="field">
              <label :for="`adr-${index}-consequences`">{{ t('adr.consequences') }}</label>
              <textarea :id="`adr-${index}-consequences`" v-model="adrDrafts[index].consequences" rows="3" :disabled="busy"></textarea>
            </div>
          </div>
        </template>
      </article>
    </div>

    <!-- Global skills become files in the configuration repository. Only the text can be edited. -->
    <div v-if="skillProposals.length > 0" class="stack concept" data-test="plan-skills">
      <h3>{{ t('plan.skill.heading') }}</h3>
      <p class="muted small" data-test="plan-skills-hint">{{ t('plan.skill.hint') }}</p>
      <p v-if="skillsOpen && needsSkillDecision" class="muted small">{{ t('plan.skill.needDecision') }}</p>
      <article v-for="(proposal, index) in skillProposals" :key="index" class="slice stack tight" data-test="plan-skill">
        <header class="row spread">
          <h4>
            {{ proposal.name }}
            <span class="badge active">{{ t('plan.global.badge') }}</span>
          </h4>
          <span
            v-if="skillStates[index] && skillStates[index].state !== 'proposed'"
            class="badge"
            :class="skillStates[index].state === 'accepted' ? 'good' : 'neutral'"
          >
            {{ proposalStateText(skillStates[index].state) }}
          </span>
        </header>
        <p>{{ proposal.description }}</p>
        <pre v-if="skillPicks[index] !== 'edit' || !skillsOpen" class="codeblock" data-test="skill-text">{{ proposal.text }}</pre>
        <template v-if="skillsOpen">
          <div class="segmented" role="group" :aria-label="t('plan.skill.decisionFor', { name: proposal.name })">
            <button type="button" data-test="skill-accept" :aria-pressed="skillPicks[index] === 'accept'" :disabled="busy" @click="skillPicks[index] = 'accept'">
              {{ t('plan.adr.accept') }}
            </button>
            <button type="button" data-test="skill-edit" :aria-pressed="skillPicks[index] === 'edit'" :disabled="busy" @click="skillPicks[index] = 'edit'">
              {{ t('plan.adr.edit') }}
            </button>
            <button type="button" data-test="skill-reject" :aria-pressed="skillPicks[index] === 'reject'" :disabled="busy" @click="skillPicks[index] = 'reject'">
              {{ t('plan.adr.reject') }}
            </button>
          </div>
          <div v-if="skillPicks[index] === 'edit'" class="field">
            <label :for="`skill-${index}-text`">{{ t('plan.skill.textLabel') }}</label>
            <textarea :id="`skill-${index}-text`" v-model="skillDrafts[index]" class="code" rows="14" :disabled="busy"></textarea>
          </div>
        </template>
      </article>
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
