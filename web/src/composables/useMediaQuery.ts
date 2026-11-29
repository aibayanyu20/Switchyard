import type { Ref } from 'vue'
import { onBeforeUnmount, ref } from 'vue'

/** Reactive `window.matchMedia(q).matches`; the listener is removed on unmount. */
export function useMediaQuery(q: string): Ref<boolean> {
  const mql = typeof window !== 'undefined' && window.matchMedia ? window.matchMedia(q) : null
  const matches = ref(mql?.matches ?? false)
  const onChange = (e: MediaQueryListEvent) => { matches.value = e.matches }
  mql?.addEventListener('change', onChange)
  onBeforeUnmount(() => mql?.removeEventListener('change', onChange))
  return matches
}
