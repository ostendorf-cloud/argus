import { ref } from 'vue'

export interface ConfirmRequest {
  /** The question, a short heading. */
  title: string
  /** What happens and whether it can be undone. */
  message: string
  /** The primary button, named after the action. */
  confirmLabel: string
  /** A destructive action puts the focus on the cancel button. */
  destructive?: boolean
}

/** The request the dialog shows now. The dialog of the app reads it. */
export const pendingConfirm = ref<ConfirmRequest | null>(null)

let resolver: ((answer: boolean) => void) | null = null
let opener: Element | null = null

function ask(request: ConfirmRequest): Promise<boolean> {
  // A second question while one is open answers the first with no.
  const open = pendingConfirm.value !== null
  const inherited = opener
  resolver?.(false)
  // The focus sits in the open dialog or nowhere then, so the control that opened the first
  // question is the one the focus returns to when the second is answered.
  const active = document.activeElement
  const inDialog = !active || active === document.body || active.closest('dialog') !== null
  opener = open && inDialog ? inherited : active
  pendingConfirm.value = request
  return new Promise<boolean>((resolve) => {
    resolver = resolve
  })
}

function answer(value: boolean): void {
  const done = resolver
  const back = opener
  resolver = null
  opener = null
  pendingConfirm.value = null
  done?.(value)
  // The focus goes back to the control that opened the dialog.
  if (back instanceof HTMLElement && back.isConnected) back.focus()
}

/**
 * Closes the open question as cancelled and leaves the focus alone. The router uses it when the
 * page changed: the control that opened the question may belong to the page that is gone.
 */
function dismiss(): void {
  const done = resolver
  resolver = null
  opener = null
  pendingConfirm.value = null
  done?.(false)
}

/** The call sites use these. A test replaces `ask` to answer without a dialog. */
export const confirmation = { ask, answer, dismiss }
