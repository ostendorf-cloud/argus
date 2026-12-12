<script setup lang="ts">
// A modal on the native dialog element: the browser traps the focus, closes on Escape and
// gives the focus back to the control that opened it. "center" is the dialog for a form,
// a full screen sheet at phone width. "left" is the navigation drawer.
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { t } from '../i18n'
import { clearErrorsSince, errorMark } from '../state'
import { lockScroll, unlockScroll } from '../lib/scrollLock'
import AppIcon from './AppIcon.vue'
import ErrorBanner from './ErrorBanner.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    /** The accessible name. With a title it is also the visible heading. */
    label: string
    placement?: 'center' | 'left'
    /** Shows a header with the label and a close button. */
    titled?: boolean
    /** A wider dialog, for a form with tabs. */
    wide?: boolean
  }>(),
  { placement: 'center', titled: true, wide: false },
)
const emit = defineEmits<{ close: [] }>()

const dialog = ref<HTMLDialogElement | null>(null)

// Some environments, the test DOM among them, have the element but not its methods.
function show(element: HTMLDialogElement): void {
  if (element.hasAttribute('open')) return
  if (typeof element.showModal === 'function') element.showModal()
  else element.setAttribute('open', '')
  // The page behind the dialog does not scroll.
  lockScroll()
}

function hide(element: HTMLDialogElement): void {
  if (!element.hasAttribute('open')) return
  unlockScroll()
  if (typeof element.close === 'function') {
    element.close()
    return
  }
  element.removeAttribute('open')
  element.dispatchEvent(new Event('close'))
}

function sync(): void {
  if (!dialog.value) return
  if (props.open) show(dialog.value)
  else hide(dialog.value)
}

// The dialog shows only the errors reported while it is open, and forgets them when it closes.
const errorSince = ref(errorMark())

function takeMark(): void {
  errorSince.value = errorMark()
}

function dropErrors(): void {
  clearErrorsSince(errorSince.value)
  takeMark()
}

onMounted(() => {
  if (props.open) takeMark()
  sync()
})
watch(
  () => props.open,
  (open) => {
    if (open) takeMark()
    else if (props.placement === 'center') dropErrors()
    sync()
  },
  { flush: 'post' },
)
onBeforeUnmount(() => {
  if (props.open && props.placement === 'center') clearErrorsSince(errorSince.value)
  if (dialog.value) hide(dialog.value)
})

// A click on the dialog element itself is a click on the backdrop: the content fills it.
function onClick(event: MouseEvent): void {
  if (event.target === dialog.value) emit('close')
}

// One press of Escape raises the keydown and then the cancel event. Both ask to close, and the
// parent must hear of it once, so it can show an unsaved prompt once.
let escapeSeen = false

function escape(event: Event): void {
  event.preventDefault()
  if (escapeSeen) return
  escapeSeen = true
  setTimeout(() => {
    escapeSeen = false
  })
  emit('close')
}

function onNativeClose(): void {
  if (props.open) emit('close')
}
</script>

<template>
  <dialog
    ref="dialog"
    class="modal"
    :class="[placement, { wide }]"
    role="dialog"
    aria-modal="true"
    :aria-label="label"
    @click="onClick"
    @cancel="escape"
    @close="onNativeClose"
    @keydown.esc="escape"
  >
    <div class="modal-box">
      <header v-if="titled" class="modal-head">
        <h2>{{ label }}</h2>
        <button type="button" class="icon-btn" :aria-label="t('action.close')" :title="t('action.close')" @click="emit('close')">
          <AppIcon name="close" />
        </button>
      </header>
      <!-- The banner of the page sits behind the backdrop. A failed action of the form says why here. -->
      <ErrorBanner v-if="open && placement === 'center'" :since="errorSince" data-test="modal-errors" />
      <div class="modal-body" :class="{ padded: titled }">
        <slot />
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.modal {
  padding: 0;
  border: 0;
  background: var(--surface);
  color: var(--text);
  box-shadow: var(--shadow-lg);
}

.modal:not([open]) {
  display: none;
}

.modal::backdrop {
  background: rgb(10 12 16 / 0.5);
}

/* The browser centres a modal dialog by itself. */
.modal.center {
  width: min(calc(100vw - 2 * var(--s6)), 640px);
  max-width: none;
  max-height: min(calc(100dvh - 2 * var(--s6)), 860px);
  border: 1px solid var(--border);
  border-radius: var(--radius-lg);
  overflow: hidden;
}

.modal.center.wide {
  width: min(calc(100vw - 2 * var(--s6)), 780px);
}

.modal.center .modal-box {
  max-height: inherit;
}

.modal.left {
  position: fixed;
  inset: 0 auto 0 0;
  width: min(86vw, 300px);
  max-width: none;
  height: 100dvh;
  max-height: none;
  margin: 0;
  border-right: 1px solid var(--border);
}

.modal.left .modal-box {
  height: 100%;
}

.modal-box {
  display: flex;
  flex-direction: column;
  min-height: 0;
}

.modal-head {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--s3);
  min-height: var(--bar-height);
  padding: 0 var(--s3) 0 var(--s6);
  border-bottom: 1px solid var(--border);
}

.modal-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

.modal-body.padded {
  padding: var(--s6);
}

/* Phone: the form dialog is a full screen sheet. */
@media (max-width: 640px) {
  .modal.center {
    position: fixed;
    inset: 0;
    width: 100vw;
    height: 100dvh;
    max-height: none;
    margin: 0;
    border: 0;
    border-radius: 0;
  }

  /* The wide variant must not keep its own width: it has the same weight as this rule. */
  .modal.center,
  .modal.center.wide {
    width: 100vw;
  }

  .modal.center .modal-box {
    height: 100%;
    max-height: none;
  }

  .modal-head {
    padding-left: var(--s4);
  }

  .modal-body.padded {
    padding: var(--s4);
  }
}

@media (prefers-reduced-motion: no-preference) {
  .modal.center[open] {
    animation: rise 0.14s ease-out;
  }

  .modal.left[open] {
    animation: slide-left 0.16s ease-out;
  }
}

@keyframes rise {
  from {
    transform: translateY(10px);
    opacity: 0;
  }
}

@keyframes slide-left {
  from {
    transform: translateX(-24px);
    opacity: 0;
  }
}
</style>
