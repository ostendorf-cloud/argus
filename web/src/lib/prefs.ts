// Small per browser preferences. Storage can be missing or blocked, for example in a
// private window, so every access is guarded and the app works without it.

export function readPref(key: string): string | null {
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

export function writePref(key: string, value: string | null): void {
  try {
    if (value === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, value)
  } catch {
    // The choice then holds for this page load only.
  }
}
