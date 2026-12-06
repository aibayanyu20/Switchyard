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
  async function loadProfiles(): Promise<RuleProfile[]> {
    const list = (await ruleProfilesApi.list()) ?? []
    profiles.value = list
    loaded.value.profiles = true
    return list
  }
  async function loadExternals() {
    externals.value = (await externalSubsApi.list()) ?? []
    loaded.value.externals = true
  }
  async function ensureExternals() {
    if (!loaded.value.externals)
      await loadExternals().catch(() => {})
  }
  // many device cards ask at once: one request
  let profilesPending: Promise<unknown> | null = null
  async function ensureProfiles() {
    if (loaded.value.profiles)
      return
    profilesPending ??= loadProfiles().catch(() => {}).finally(() => (profilesPending = null))
    await profilesPending
  }
  /** v0.20: name of a 规则方案 (「#3」 until the list is loaded) */
  const profileName = (id: number) => profiles.value.find(p => p.id === id)?.name ?? `#${id}`
  /** v0.32: profiles any device / subscriber may choose (not a device's private copy) */
  const sharedProfiles = computed(() => profiles.value.filter(p => p.ownerDeviceId == null))
  /** v0.32: device-private copies (设备专用) */
  const privateProfiles = computed(() => profiles.value.filter(p => p.ownerDeviceId != null))
  /** v0.32: the private copy owned by device id, if any */
  const privateOf = (deviceId: number) => privateProfiles.value.find(p => p.ownerDeviceId === deviceId)
  function upsertProfile(p: RuleProfile) {
    const i = profiles.value.findIndex(x => x.id === p.id)
    if (i >= 0)
      profiles.value.splice(i, 1, p)
    else profiles.value.push(p)
  }
  function dropProfile(id: number) {
    profiles.value = profiles.value.filter(p => p.id !== id)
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
    profileName,
    sharedProfiles,
    privateProfiles,
    privateOf,
    upsertProfile,
    dropProfile,
    upsertSubscriber,
    upsertExternal,
    extName,
  }
})
