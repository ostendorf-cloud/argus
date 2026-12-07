<script setup lang="ts">
import { reactive, ref } from 'vue'
import { api } from '../api/client'
import type { Limits, NewWorkItem, Repository, WorkItem } from '../api/types'
import { splitLines } from '../lib/format'
import { reportError } from '../state'

defineProps<{ repositories: Repository[] }>()
const emit = defineEmits<{ created: [item: WorkItem] }>()

type LimitKey = keyof Limits

const limitFields: { key: LimitKey; label: string; hint: string }[] = [
  { key: 'max_changed_lines', label: 'Changed lines', hint: 'Per pull request, without generated files' },
  { key: 'max_context_tokens', label: 'Context tokens', hint: 'Per step' },
  { key: 'max_rework_rounds', label: 'Rework rounds', hint: 'Then a card opens' },
  { key: 'max_attempts', label: 'Attempts', hint: 'Per step' },
  { key: 'max_ci_reruns', label: 'CI reruns', hint: 'Per head commit' },
]

function emptyLimits(): Record<LimitKey, number | ''> {
  return {
    max_changed_lines: '',
    max_context_tokens: '',
    max_rework_rounds: '',
    max_attempts: '',
    max_ci_reruns: '',
  }
}

const form = reactive({
  repository_id: '',
  title: '',
  body: '',
  priority: 1,
  planned: '',
  generated: '',
  limits: emptyLimits(),
})
const busy = ref(false)
const problem = ref('')

// An empty limit field means zero, and zero means the default of the server.
function limitValue(key: LimitKey): number {
  const raw = form.limits[key]
  const value = typeof raw === 'number' ? raw : Number(raw)
  return Number.isFinite(value) && value > 0 ? Math.floor(value) : 0
}

function reset(): void {
  form.title = ''
  form.body = ''
  form.priority = 1
  form.planned = ''
  form.generated = ''
  form.limits = emptyLimits()
}

async function submit(): Promise<void> {
  problem.value = ''
  if (form.repository_id === '') {
    problem.value = 'Choose a repository.'
    return
  }
  if (form.title.trim() === '' || form.body.trim() === '') {
    problem.value = 'Title and plan are required.'
    return
  }
  const body: NewWorkItem = {
    repository_id: form.repository_id,
    title: form.title.trim(),
    body: form.body,
    priority: form.priority,
    planned_paths: splitLines(form.planned),
    generated_paths: splitLines(form.generated),
    limits: {
      max_changed_lines: limitValue('max_changed_lines'),
      max_context_tokens: limitValue('max_context_tokens'),
      max_rework_rounds: limitValue('max_rework_rounds'),
      max_attempts: limitValue('max_attempts'),
      max_ci_reruns: limitValue('max_ci_reruns'),
    },
  }
  busy.value = true
  try {
    const created = await api.addWorkItem(body)
    reset()
    emit('created', created)
  } catch (cause) {
    reportError(cause)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <form class="stack" novalidate @submit.prevent="submit">
    <div class="form-grid">
      <div class="field">
        <label for="wi-repository">Repository</label>
        <select id="wi-repository" v-model="form.repository_id" required :disabled="busy">
          <option value="" disabled>Choose a repository</option>
          <option v-for="repository in repositories" :key="repository.id" :value="repository.id">
            {{ repository.name }}{{ repository.paused ? ' (paused)' : '' }}
          </option>
        </select>
      </div>
      <div class="field">
        <label for="wi-priority">Priority</label>
        <select id="wi-priority" v-model.number="form.priority" :disabled="busy">
          <option :value="0">Low</option>
          <option :value="1">Normal</option>
          <option :value="2">High</option>
        </select>
      </div>
    </div>

    <div class="field">
      <label for="wi-title">Title</label>
      <input id="wi-title" v-model="form.title" type="text" required :disabled="busy" />
    </div>

    <div class="field">
      <label for="wi-body">Plan</label>
      <textarea id="wi-body" v-model="form.body" class="code" rows="8" required :disabled="busy"></textarea>
      <span class="hint">Markdown. The implementer and the reviewer get exactly this text.</span>
    </div>

    <div class="form-grid">
      <div class="field">
        <label for="wi-planned">Planned paths</label>
        <textarea id="wi-planned" v-model="form.planned" class="code" rows="3" :disabled="busy"></textarea>
        <span class="hint">One per line. The diff has to stay inside these paths.</span>
      </div>
      <div class="field">
        <label for="wi-generated">Generated paths</label>
        <textarea id="wi-generated" v-model="form.generated" class="code" rows="3" :disabled="busy"></textarea>
        <span class="hint">One per line. They do not count towards the size limit.</span>
      </div>
    </div>

    <details>
      <summary>Advanced</summary>
      <div class="form-grid">
        <div v-for="field in limitFields" :key="field.key" class="field">
          <label :for="`wi-${field.key}`">{{ field.label }}</label>
          <input
            :id="`wi-${field.key}`"
            v-model="form.limits[field.key]"
            type="number"
            min="0"
            step="1"
            inputmode="numeric"
            placeholder="Default"
            :disabled="busy"
          />
          <span class="hint">{{ field.hint }}. Empty means the default.</span>
        </div>
      </div>
    </details>

    <p v-if="problem !== ''" class="problem" role="alert">{{ problem }}</p>

    <div class="row">
      <button type="submit" class="btn primary" :disabled="busy">Add work item</button>
    </div>
  </form>
</template>

<style scoped>
.problem {
  color: var(--bad-text);
  background: var(--bad-bg);
  padding: 8px 10px;
  border-radius: 6px;
}
</style>
