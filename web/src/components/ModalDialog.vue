<script setup lang="ts">
// A modal on the native dialog element: the browser traps the focus, closes on Escape and
// gives the focus back to the control that opened it. It slides in from one side.
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AppIcon from './AppIcon.vue'

const props = withDefaults(
  defineProps<{
    open: boolean
    /** The accessible name. With a title it is also the visible heading. */
    label: string
    side?: 'left' | 'right'
    /** Shows a header with the label and a close button. */
    titled?: boolean
    wide?: boolean
  }>(),
  { side: 'right', titled: true, wide: false },
)
const emit = defineEmits<{ close: [] }>()

const dialog = ref<HTMLDialogElement | null>(null)

// Some environments, the test DOM among them, have the element but not its methods.
function show(element: HTMLDialogElement): void {
  if (element.hasAttribute('open')) return
  if (typeof element.showModal === 'function') element.showModal()
  else element.setAttribute('open', '')
}

function hide(element: HTMLDialogElement): void {
  if (!element.hasAttribute('open')) return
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

onMounted(sync)
watch(() => props.open, sync, { flush: 'post' })
onBeforeUnmount(() => {
  if (dialog.value) hide(dialog.value)
})

// A click on the dialog element itself is a click on the backdrop: the content fills it.
function onClick(event: MouseEvent): void {
  if (event.target === dialog.value) emit('close')
}

// The browser closes the dialog on Escape by itself. The parent only has to learn of it.
function onCancel(event: Event): void {
  event.preventDefault()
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
    :class="[side, { wide }]"
    :aria-label="label"
    @click="onClick"
    @cancel="onCancel"
    @close="onNativeClose"
    @keydown.esc.prevent="emit('close')"
  >
    <div class="modal-box">
      <header v-if="titled" class="modal-head">
        <h2>{{ label }}</h2>
        <button type="button" class="icon-btn" aria-label="Close" @click="emit('close')">
          <AppIcon name="close" />
        </button>
      </header>
      <div class="modal-body" :class="{ padded: titled }">
        <slot />
      </div>
    </div>
  </dialog>
</template>

<style scoped>
.modal {
  position: fixed;
  inset: 0;
  width: min(100vw, 520px);
  max-width: none;
  height: 100dvh;
  max-height: none;
  margin: 0;
  padding: 0;
  border: 0;
  background: var(--surface);
  color: var(--text);
  box-shadow: var(--shadow-lg);
}

.modal:not([open]) {
  display: none;
}

.modal.right {
  left: auto;
  border-left: 1px solid var(--border);
}

.modal.left {
  right: auto;
  width: min(86vw, 288px);
  border-right: 1px solid var(--border);
}

.modal.wide {
  width: min(100vw, 1040px);
}

.modal::backdrop {
  background: rgb(10 12 16 / 0.5);
}

.modal-box {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.modal-head {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: var(--bar-height);
  padding: 0 12px 0 20px;
  border-bottom: 1px solid var(--border);
}

.modal-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
}

.modal-body.padded {
  padding: 20px;
}

@media (prefers-reduced-motion: no-preference) {
  .modal.right[open] {
    animation: slide-right 0.16s ease-out;
  }

  .modal.left[open] {
    animation: slide-left 0.16s ease-out;
  }
}

@keyframes slide-right {
  from {
    transform: translateX(24px);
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
