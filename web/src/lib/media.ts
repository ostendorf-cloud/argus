import { onBeforeUnmount, ref, type Ref } from 'vue'

/** Below this width the sidebar becomes a drawer. The style sheet has no copy of it. */
export const NARROW_QUERY = '(max-width: 899px)'

/** A media query as a ref. Without matchMedia it is false and stays false. */
export function useMediaQuery(query: string): Ref<boolean> {
  const matches = ref(false)
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return matches

  const list = window.matchMedia(query)
  matches.value = list.matches
  const update = (event: MediaQueryListEvent): void => {
    matches.value = event.matches
  }
  list.addEventListener('change', update)
  onBeforeUnmount(() => list.removeEventListener('change', update))
  return matches
}
