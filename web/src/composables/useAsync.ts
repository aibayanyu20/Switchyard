import type { Ref } from 'vue'
import { ref, shallowRef } from 'vue'

export interface AsyncState<T, A extends unknown[]> {
  data: Ref<T | undefined>
  loading: Ref<boolean>
  error: Ref<unknown>
  run: (...args: A) => Promise<T | undefined>
}

/**
 * Wraps an async loader with loading / error state. Errors are already shown
 * by the http client, so run() resolves to undefined instead of throwing.
 */
export function useAsync<T, A extends unknown[] = []>(fn: (...args: A) => Promise<T>): AsyncState<T, A> {
  const data = shallowRef<T>()
  const loading = ref(false)
  const error = shallowRef<unknown>(null)
  let seq = 0

  async function run(...args: A): Promise<T | undefined> {
    const my = ++seq
    loading.value = true
    error.value = null
    try {
      const v = await fn(...args)
      if (my === seq)
        data.value = v
      return v
    }
    catch (e) {
      if (my === seq)
        error.value = e
      return undefined
    }
    finally {
      if (my === seq)
        loading.value = false
    }
  }

  return { data: data as Ref<T | undefined>, loading, error, run }
}

/** Loading flag for a mutation; returns undefined on failure. */
export function useAction<A extends unknown[], R>(fn: (...args: A) => Promise<R>) {
  const pending = ref(false)
  async function exec(...args: A): Promise<R | undefined> {
    pending.value = true
    try {
      return await fn(...args)
    }
    catch {
      return undefined
    }
    finally {
      pending.value = false
    }
  }
  return { pending, exec }
}
