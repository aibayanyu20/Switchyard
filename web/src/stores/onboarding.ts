import type { AddressesResponse } from '@/api/types'
import { defineStore } from 'pinia'
import { ref, watch } from 'vue'
import { settingsApi, statusApi } from '@/api'
import { useStatusStore } from './status'

const KEY = 'sy-onboarding'

interface Persisted {
  /** user hid the quick-start checklist */
  dismissed: boolean
  /** a connection check succeeded at least once */
  checked: boolean
  /** user chose to continue without nodes */
  skipNodes: boolean
}

function read(): Persisted {
  const def: Persisted = { dismissed: false, checked: false, skipNodes: false }
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw)
      return def
    const v = JSON.parse(raw) as Partial<Persisted>
    return { dismissed: !!v.dismissed, checked: !!v.checked, skipNodes: !!v.skipNodes }
  }
  catch {
    return def
  }
}

/** Quick-start progress (per browser) and helpers shared by the guided UI. */
export const useOnboardingStore = defineStore('onboarding', () => {
  const initial = read()
  const dismissed = ref(initial.dismissed)
  const checked = ref(initial.checked)
  const skipNodes = ref(initial.skipNodes)

  watch([dismissed, checked, skipNodes], () => {
    try {
      localStorage.setItem(KEY, JSON.stringify({ dismissed: dismissed.value, checked: checked.value, skipNodes: skipNodes.value }))
    }
    catch {}
  })

  // detected server addresses (fetched once per session)
  const addresses = ref<AddressesResponse | null>(null)
  const addressesLoading = ref(false)
  async function loadAddresses(force = false) {
    if ((addresses.value && !force) || addressesLoading.value)
      return
    addressesLoading.value = true
    try {
      addresses.value = await statusApi.addresses()
    }
    catch {}
    finally {
      addressesLoading.value = false
    }
  }

  /** Saves only publicHost (keeps every other setting as the server has it). */
  async function savePublicHost(host: string) {
    const { settings } = await settingsApi.get()
    await settingsApi.save({ ...settings, publicHost: host.trim() })
    await useStatusStore().load()
  }

  return {
    dismissed,
    checked,
    skipNodes,
    addresses,
    addressesLoading,
    loadAddresses,
    savePublicHost,
    dismiss: () => { dismissed.value = true },
    restore: () => { dismissed.value = false },
    markChecked: () => { checked.value = true },
  }
})
