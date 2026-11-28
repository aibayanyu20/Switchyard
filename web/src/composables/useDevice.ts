import type { Ref } from 'vue'
import type { Device, Rule } from '@/api/types'
import { ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import { useStatusStore } from '@/stores/status'
import { deviceInput } from '@/utils/device'

/** Loads one device and exposes the mutations used by the detail page. */
export function useDevice(id: Ref<number>) {
  const device = shallowRef<Device | null>(null)
  const loading = ref(false)
  const notFound = ref(false)
  const statusStore = useStatusStore()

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

  function set(d: Device) {
    device.value = d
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

  async function regeneratePassword() {
    if (!device.value)
      return
    set((await devicesApi.regeneratePassword(device.value.id)).device)
  }

  return { device, loading, notFound, load, set, update, saveRules, regeneratePassword }
}
