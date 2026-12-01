import type { Device, DeviceCheck } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
import { devicesApi } from '@/api'

/** Shared device list: the devices page, and the nodes page (for "被使用"). */
export const useDevicesStore = defineStore('devices', () => {
  const devices = ref<Device[]>([])
  const loaded = ref(false)
  const loading = ref(false)
  /** v0.16: why the last load() failed (null after a successful one): pages show LoadError */
  const error = ref<string | null>(null)

  async function load() {
    loading.value = true
    try {
      devices.value = (await devicesApi.list()).devices ?? []
      loaded.value = true
      error.value = null
    }
    catch (e) {
      // the http client already toasted it; keep the reason for the page
      error.value = e instanceof Error ? e.message : String(e)
    }
    finally {
      loading.value = false
    }
  }

  async function ensure() {
    if (!loaded.value && !loading.value)
      await load()
  }

  function upsert(d: Device) {
    const i = devices.value.findIndex(x => x.id === d.id)
    if (i >= 0)
      devices.value.splice(i, 1, d)
    else devices.value.push(d)
  }

  function remove(ids: number | number[]) {
    const drop = new Set(Array.isArray(ids) ? ids : [ids])
    devices.value = devices.value.filter(d => !drop.has(d.id))
  }

  function setEnabled(ids: number[], enabled: boolean) {
    const s = new Set(ids)
    for (const d of devices.value) {
      if (s.has(d.id))
        d.enabled = enabled
    }
  }

  function setCheck(id: number, check: DeviceCheck) {
    const d = devices.value.find(x => x.id === id)
    if (d)
      d.lastCheck = check
  }

  return { devices, loaded, loading, error, load, ensure, upsert, remove, setEnabled, setCheck }
})
