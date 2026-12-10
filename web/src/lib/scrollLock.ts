// One counter for every overlay that locks the scroll of the page: the dialogs and the
// navigation drawer. The page scrolls again when the last overlay lets go.
let holders = 0

export function lockScroll(): void {
  holders += 1
  document.body.style.overflow = 'hidden'
}

export function unlockScroll(): void {
  if (holders === 0) return
  holders -= 1
  if (holders === 0) document.body.style.overflow = ''
}

/** The number of overlays that hold the lock. For tests. */
export function scrollLockHolders(): number {
  return holders
}
