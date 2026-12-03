import type { RequestOptions } from '@/api/http'
import type { LibrarySet, UserRuleSet } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { rulesApi, settingsApi } from '@/api'

/**
 * What a rule's 规则集 condition can pick: the built-in categories (v0.22
 * 内置规则库, read-only) and the user's own sets (Settings.ruleSets, saved
 * through PUT /api/settings).
 */
export const useRuleSetsStore = defineStore('ruleSets', () => {
  const ruleSets = ref<UserRuleSet[]>([])
  const library = ref<LibrarySet[]>([])
  const libraryUpdatedAt = ref('')
  const loaded = ref(false)
  const loading = ref(false)

  async function load() {
    loading.value = true
    try {
      const [st, lib] = await Promise.all([settingsApi.get(), rulesApi.library()])
      ruleSets.value = st.settings.ruleSets ?? []
      library.value = lib.sets
      libraryUpdatedAt.value = lib.updatedAt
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

  /** every name a rule may use */
  const names = computed(() => [...library.value.map(s => s.name), ...ruleSets.value.map(s => s.name)])
  /** 「AI 服务」 (label) or the name */
  const label = (name: string) => (library.value.find(s => s.name === name) ?? ruleSets.value.find(s => s.name === name))?.label || name

  return { ruleSets, library, libraryUpdatedAt, names, loaded, loading, load, ensure, save, label }
})
