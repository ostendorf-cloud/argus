<script setup lang="ts">
// The one dialog for a confirmation. It sits once in the app and answers the promise of
// confirmation.ask(). Escape, the backdrop and the cancel button answer no.
import { computed, nextTick, ref, watch } from 'vue'
import { t } from '../i18n'
import { confirmation, pendingConfirm } from '../lib/confirm'
import ModalDialog from './ModalDialog.vue'

const request = computed(() => pendingConfirm.value)
const cancelButton = ref<HTMLButtonElement | null>(null)
const confirmButton = ref<HTMLButtonElement | null>(null)

// The focus starts on the cancel button for a destructive action and on the primary one else.
watch(request, async (current) => {
  if (!current) return
  await nextTick()
  const target = current.destructive === false ? confirmButton.value : cancelButton.value
  target?.focus()
})
</script>

<template>
  <ModalDialog v-if="request" :open="true" :label="request.title" @close="confirmation.answer(false)">
    <div class="stack" data-test="confirm-dialog">
      <p class="prewrap" data-test="confirm-message">{{ request.message }}</p>
      <div class="row form-actions">
        <button
          ref="cancelButton"
          type="button"
          class="btn"
          autofocus
          data-test="confirm-cancel"
          @click="confirmation.answer(false)"
        >
          {{ t('confirm.back') }}
        </button>
        <button
          ref="confirmButton"
          type="button"
          class="btn"
          :class="request.destructive === false ? 'primary' : 'danger'"
          data-test="confirm-accept"
          @click="confirmation.answer(true)"
        >
          {{ request.confirmLabel }}
        </button>
      </div>
    </div>
  </ModalDialog>
</template>
