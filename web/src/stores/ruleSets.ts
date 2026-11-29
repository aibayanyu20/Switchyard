import type { RequestOptions } from '@/api/http'
import type { UserRuleSet } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { settingsApi } from '@/api'

/** v0.9 我的规则集 (Settings.ruleSets): loaded once, saved through PUT /api/settings. */
export const useRuleSetsStore = defineStore('ruleSets', () => {
  const ruleSets = ref<UserRuleSet[]>([])
  const loaded = ref(false)
  const loading = ref(false)

  async function load() {
    loading.value = true
    try {
      ruleSets.value = (await settingsApi.get()).settings.ruleSets ?? []
      loaded.value = true
    }
    catch {
      // message already shown by the http client
    }
    finally {
      loading.value = false
    }
  }

  async function ensure() {
    if (!loaded.value && !loading.value)
      await load()
  }

  /** replaces the whole list; 409 rule_set_in_use when a removed set is still referenced */
  async function save(next: UserRuleSet[], opts?: RequestOptions) {
    const res = await settingsApi.saveRuleSets(next, opts)
    ruleSets.value = res.settings.ruleSets ?? next
    loaded.value = true
    return res
  }

  const byName = (name: string) => ruleSets.value.find(s => s.name === name)
  /** 「广告列表」 (label) or the name */
  const label = (name: string) => byName(name)?.label || name

  return { ruleSets, loaded, loading, load, ensure, save, byName, label }
})
