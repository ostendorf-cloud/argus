<script setup lang="ts">
// Dictates into a text field with the speech recognition of the browser. Where the
// browser has none, nothing is rendered.
import { computed, onBeforeUnmount, ref } from 'vue'
import { locale, t } from '../i18n'
import {
  appendDictated,
  createDictation,
  dictationLanguage,
  recognitionConstructor,
  type Dictation,
} from '../lib/dictation'

// "quiet" keeps the note about the speech service out of sight until the button is used.
// It is then still in the tooltip and read out with the button. A list of many fields
// would otherwise repeat the same sentence under each of them.
const props = defineProps<{ modelValue: string; disabled?: boolean; quiet?: boolean }>()
const hintId = `dictation-hint-${Math.random().toString(36).slice(2, 9)}`
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()

const Ctor = recognitionConstructor()
const recording = ref(false)
const interim = ref('')
const problem = ref('')
let session: Dictation | null = null

const label = computed(() => (recording.value ? t('dictation.stop') : t('dictation.start')))

// Escape ends the dictation and nothing else: not the dialog around the field.
function onEscape(event: KeyboardEvent): void {
  if (event.key !== 'Escape' || !recording.value) return
  event.preventDefault()
  event.stopPropagation()
  session?.stop()
}

function cleanup(): void {
  recording.value = false
  interim.value = ''
  session = null
  document.removeEventListener('keydown', onEscape, true)
}

function toggle(): void {
  if (!Ctor) return
  if (session) {
    session.stop()
    return
  }
  problem.value = ''
  session = createDictation(Ctor, dictationLanguage(locale.value), {
    onInterim: (text) => {
      interim.value = text
    },
    onFinal: (text) => emit('update:modelValue', appendDictated(props.modelValue, text)),
    onEnd: cleanup,
    onError: (code) => {
      problem.value =
        code === 'not-allowed' || code === 'service-not-allowed'
          ? t('dictation.denied')
          : t('dictation.failed', { code })
    },
  })
  recording.value = true
  document.addEventListener('keydown', onEscape, true)
  session.start()
}

onBeforeUnmount(() => {
  session?.stop()
  cleanup()
})
</script>

<template>
  <div v-if="Ctor" class="dictate">
    <button
      type="button"
      class="btn small mic"
      :class="{ recording }"
      :aria-pressed="recording"
      :title="t('dictation.hint')"
      :aria-describedby="hintId"
      :disabled="disabled"
      data-test="dictate"
      @click="toggle"
    >
      <span class="dot" aria-hidden="true"></span>
      {{ label }}
    </button>
    <p class="status small" aria-live="polite">
      <template v-if="recording">
        <span v-if="interim" class="interim">{{ interim }}</span>
        <span v-else class="muted">{{ t('dictation.listening') }}</span>
      </template>
      <span v-else-if="problem" class="problem">{{ problem }}</span>
    </p>
    <p :id="hintId" class="hint small muted" :class="{ 'sr-only': quiet && !recording }">
      {{ t('dictation.hint') }}
    </p>
  </div>
</template>

<style scoped>
.dictate {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2) var(--s3);
}

.mic {
  flex: none;
}

.dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  border: 2px solid var(--muted);
}

.mic.recording {
  border-color: var(--bad-dot);
  color: var(--bad-text);
  background: var(--bad-bg);
}

.mic.recording .dot {
  border-color: var(--bad-dot);
  background: var(--bad-dot);
}

@media (prefers-reduced-motion: no-preference) {
  .mic.recording .dot {
    animation: beat 1.1s ease-in-out infinite;
  }
}

@keyframes beat {
  50% {
    opacity: 0.35;
  }
}

.status {
  flex: 1 1 200px;
  min-width: 0;
}

.status:empty {
  display: none;
}

.hint:not(.sr-only) {
  flex-basis: 100%;
}

.interim {
  font-style: italic;
}

.problem {
  color: var(--bad-text);
}
</style>
