import type { ExternalSub, RuleProfile, Subscriber } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { externalSubsApi, ruleProfilesApi, subscribersApi } from '@/api'

/** v0.10 订阅用户, 规则方案 and 外部订阅 (订阅 page, 用量 page, target labels). */
export const useSubscriptionsStore = defineStore('subscriptions', () => {
  const subscribers = ref<Subscriber[]>([])
  const profiles = ref<RuleProfile[]>([])
  const externals = ref<ExternalSub[]>([])
  const loaded = ref({ subscribers: false, profiles: false, externals: false })

  async function loadSubscribers() {
    subscribers.value = (await subscribersApi.list()) ?? []
    loaded.value.subscribers = true
  }
  async function loadProfiles() {
    profiles.value = (await ruleProfilesApi.list()) ?? []
    loaded.value.profiles = true
  }
  async function loadExternals() {
    externals.value = (await externalSubsApi.list()) ?? []
    loaded.value.externals = true
  }
  async function ensureExternals() {
    if (!loaded.value.externals)
      await loadExternals().catch(() => {})
  }
  async function ensureProfiles() {
    if (!loaded.value.profiles)
      await loadProfiles().catch(() => {})
  }

  function upsertSubscriber(s: Subscriber) {
    const i = subscribers.value.findIndex(x => x.id === s.id)
    if (i >= 0)
      subscribers.value.splice(i, 1, s)
    else subscribers.value.push(s)
  }
  function upsertExternal(e: ExternalSub) {
    const i = externals.value.findIndex(x => x.id === e.id)
    if (i >= 0)
      externals.value.splice(i, 1, e)
    else externals.value.push(e)
  }

  const extNames = computed(() => new Map(externals.value.map(e => [e.id, e.name])))
  const extName = (id: number) => extNames.value.get(id)

  return {
    subscribers,
    profiles,
    externals,
    loaded,
    loadSubscribers,
    loadProfiles,
    loadExternals,
    ensureExternals,
    ensureProfiles,
    upsertSubscriber,
    upsertExternal,
    extName,
  }
})
