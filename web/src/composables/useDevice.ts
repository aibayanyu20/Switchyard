import type { Ref } from 'vue'
import type { Device, OutboundRef, Rule } from '@/api/types'
import { ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import { useDevicesStore } from '@/stores/devices'
import { useStatusStore } from '@/stores/status'
import { deviceInput } from '@/utils/device'
import { sanitizeBackups, sameBackups } from '@/utils/failover'
import { rulesSnapshot } from '@/utils/layers'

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

  async function saveRules(rules: Rule[]) {
    if (!device.value)
      return
    set((await devicesApi.saveRules(device.value.id, rules)).device)
  }

  /**
   * 上网方式: write default outbound (v0.16 with its 备用节点) and / or rules, only what changed.
   * Without `backupOutbounds` the server keeps the device's list (sanitized).
   */
  async function writeRoute(next: { rules: Rule[], defaultOutbound: OutboundRef, backupOutbounds?: OutboundRef[] }) {
    const d = device.value
    if (!d)
      return
    const backupsChanged = next.backupOutbounds !== undefined && !sameBackups(next.backupOutbounds, d.backupOutbounds)
    if (next.defaultOutbound !== d.defaultOutbound || backupsChanged) {
      await update(next.backupOutbounds !== undefined
        ? { defaultOutbound: next.defaultOutbound, backupOutbounds: sanitizeBackups(next.defaultOutbound, next.backupOutbounds) }
        : { defaultOutbound: next.defaultOutbound })
    }
    if (rulesSnapshot(next.rules) !== rulesSnapshot(d.rules ?? []))
      await saveRules(next.rules)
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
    void statusStore.load()
  }

  return { device, loading, notFound, load, set, update, saveRules, writeRoute, regeneratePassword, remove }
}
