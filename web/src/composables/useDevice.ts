import type { Ref } from 'vue'
import type { Device, OutboundRef, Rule } from '@/api/types'
import { ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import { useDevicesStore } from '@/stores/devices'
import { useStatusStore } from '@/stores/status'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { deviceInput } from '@/utils/device'
import { sanitizeBackups, sameBackups } from '@/utils/failover'
import { confirmOverwrite, feedback } from '@/utils/feedback'
import { rulesSnapshot } from '@/utils/layers'
import { sameSavedRules } from '@/utils/ruleItems'

/** Loads one device and exposes the mutations used by the detail page. */
export function useDevice(id: Ref<number>) {
  const device = shallowRef<Device | null>(null)
  const loading = ref(false)
  const notFound = ref(false)
  const statusStore = useStatusStore()
  const devicesStore = useDevicesStore()

  async function load() {
    loading.value = true
    notFound.value = false
    try {
      device.value = (await devicesApi.get(id.value)).device
    }
    catch (e) {
      if ((e as { status?: number }).status === 404)
        notFound.value = true
    }
    finally {
      loading.value = false
    }
  }

  watch(id, load, { immediate: true })

  /** keep the page, the shared list and the status counters in step */
  function set(d: Device) {
    device.value = d
    devicesStore.upsert(d)
    void statusStore.load()
  }

  async function update(patch: Parameters<typeof deviceInput>[1]) {
    if (!device.value)
      return
    set((await devicesApi.update(device.value.id, deviceInput(device.value, patch))).device)
  }

  /** the saved rules are no longer `base` (changed on another page or in another tab): take the new device */
  async function rulesMoved(did: number, base: readonly Rule[]): Promise<boolean> {
    const now = (await devicesApi.get(did)).device
    if (sameSavedRules(base, now.rules ?? [], 'device'))
      return false
    if (device.value?.id === did)
      device.value = now
    return true
  }

  /** replaces all rules; `base` = the saved list they were edited from. false = not saved (changed elsewhere, the user keeps that) */
  async function saveRules(rules: Rule[], base: readonly Rule[]): Promise<boolean> {
    const did = device.value?.id
    if (did === undefined || (await rulesMoved(did, base) && !await confirmOverwrite('这台设备的规则')))
      return false
    set((await devicesApi.saveRules(did, rules)).device)
    return true
  }

  /**
   * 上网方式: write default outbound (v0.16 with its 备用节点) and / or rules, only what changed.
   * Without `backupOutbounds` the server keeps the device's list (sanitized).
   */
  async function writeRoute(next: { rules: Rule[], defaultOutbound: OutboundRef, backupOutbounds?: OutboundRef[] }) {
    const d = device.value
    if (!d)
      return
    const rulesChanged = rulesSnapshot(next.rules) !== rulesSnapshot(d.rules ?? [])
    // the new list was made from d.rules: with an older copy it would drop rules added elsewhere
    if (rulesChanged && await rulesMoved(d.id, d.rules ?? [])) {
      feedback.message.warning('这台设备的规则刚在别的地方改过，已更新到最新，请再选一次')
      throw new Error('device rules changed elsewhere')
    }
    const backupsChanged = next.backupOutbounds !== undefined && !sameBackups(next.backupOutbounds, d.backupOutbounds)
    if (next.defaultOutbound !== d.defaultOutbound || backupsChanged) {
      await update(next.backupOutbounds !== undefined
        ? { defaultOutbound: next.defaultOutbound, backupOutbounds: sanitizeBackups(next.defaultOutbound, next.backupOutbounds) }
        : { defaultOutbound: next.defaultOutbound })
    }
    if (rulesChanged)
      set((await devicesApi.saveRules(d.id, next.rules)).device)
  }

  async function regeneratePassword() {
    if (!device.value)
      return
    set((await devicesApi.regeneratePassword(device.value.id)).device)
  }

  async function remove() {
    if (!device.value)
      return
    const did = device.value.id
    await devicesApi.remove(did)
    devicesStore.remove(did)
    // v0.32: its private copy of a 规则方案 was deleted with it
    const subs = useSubscriptionsStore()
    for (const p of subs.profiles.filter(x => x.ownerDeviceId === did))
      subs.dropProfile(p.id)
    void statusStore.load()
  }

  return { device, loading, notFound, load, set, update, saveRules, writeRoute, regeneratePassword, remove }
}
