import type { StatusResponse } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { statusApi } from '@/api'

export const useStatusStore = defineStore('status', () => {
  const status = ref<StatusResponse | null>(null)
  const loading = ref(false)
  let timer: ReturnType<typeof setInterval> | undefined
  let users = 0

  async function load() {
    loading.value = true
    try {
      status.value = await statusApi.get({ silent: true })
    }
    catch {
      // shown elsewhere / transient while polling
    }
    finally {
      loading.value = false
    }
  }

  /** Ref-counted polling; call the returned function to stop. */
  function poll(intervalMs = 15000): () => void {
    users++
    if (!timer) {
      void load()
      timer = setInterval(load, intervalMs)
    }
    return () => {
      users--
      if (users <= 0 && timer) {
        clearInterval(timer)
        timer = undefined
        users = 0
      }
    }
  }

  return { status, loading, load, poll }
})
