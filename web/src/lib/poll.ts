import { onBeforeUnmount, onMounted } from 'vue'

export const POLL_INTERVAL_MS = 15_000

/**
 * Calls refresh on mount, every 15 seconds while the tab is visible, when the tab becomes
 * visible again and when the window gets the focus. A hidden tab does not poll.
 * Returns a function that refreshes right now.
 */
export function usePolling(
  refresh: () => Promise<unknown>,
  intervalMs = POLL_INTERVAL_MS,
): () => Promise<void> {
  let timer: ReturnType<typeof setInterval> | null = null
  let running = false

  async function tick(): Promise<void> {
    if (running) return
    running = true
    try {
      await refresh()
    } finally {
      running = false
    }
  }

  function start(): void {
    if (timer === null) timer = setInterval(() => void tick(), intervalMs)
  }

  function stop(): void {
    if (timer !== null) clearInterval(timer)
    timer = null
  }

  function onVisibility(): void {
    if (document.visibilityState === 'visible') {
      void tick()
      start()
    } else {
      stop()
    }
  }

  function onFocus(): void {
    if (document.visibilityState === 'visible') void tick()
  }

  onMounted(() => {
    void tick()
    if (document.visibilityState === 'visible') start()
    document.addEventListener('visibilitychange', onVisibility)
    window.addEventListener('focus', onFocus)
  })

  onBeforeUnmount(() => {
    stop()
    document.removeEventListener('visibilitychange', onVisibility)
    window.removeEventListener('focus', onFocus)
  })

  return tick
}
