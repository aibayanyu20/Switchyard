import type { Rule } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { rulesApi } from '@/api'

/** v0.4 global rules: one list appended to every device that inherits it. */
export const useGlobalRulesStore = defineStore('globalRules', () => {
  const rules = ref<Rule[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  /** the last load failed (and nothing was loaded yet); the view offers a retry */
  const error = ref(false)

  async function load() {
    loading.value = true
    error.value = false
    try {
      rules.value = (await rulesApi.getGlobal()).rules ?? []
      loaded.value = true
    }
    catch {
      // message already shown by the http client
      error.value = true
    }
    finally {
      loading.value = false
    }
  }

  async function ensure() {
    if (!loaded.value && !loading.value)
      await load()
  }

  async function save(next: Rule[]) {
    const res = await rulesApi.saveGlobal(next)
    rules.value = res.rules ?? []
    loaded.value = true
    error.value = false
    return res
  }

  return { rules, loaded, loading, error, load, ensure, save }
})
