import { onBeforeUnmount, ref } from 'vue'

/** Current time in ms, refreshed every `intervalMs` (for relative time labels). */
export function useNow(intervalMs = 30_000) {
  const now = ref(Date.now())
  const timer = setInterval(() => (now.value = Date.now()), intervalMs)
  onBeforeUnmount(() => clearInterval(timer))
  return now
}
