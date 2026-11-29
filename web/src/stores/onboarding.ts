import type { AddressesResponse } from '@/api/types'
import type { OnboardingMode } from '@/components/onboarding/onboarding'
import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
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
  /** v0.5: how the user connects devices (null = not chosen yet) */
  mode: OnboardingMode | null
}

function read(): Persisted {
  const def: Persisted = { dismissed: false, checked: false, skipNodes: false, mode: null }
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw)
      return def
    const v = JSON.parse(raw) as Partial<Persisted>
    const mode = v.mode === 'gateway' || v.mode === 'proxy' ? v.mode : null
    return { dismissed: !!v.dismissed, checked: !!v.checked, skipNodes: !!v.skipNodes, mode }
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
  const chosenMode = ref<OnboardingMode | null>(initial.mode)

  watch([dismissed, checked, skipNodes, chosenMode], () => {
    try {
      localStorage.setItem(KEY, JSON.stringify({ dismissed: dismissed.value, checked: checked.value, skipNodes: skipNodes.value, mode: chosenMode.value }))
    }
    catch {}
  })

  /** chosen mode, else 旁路由 when it is already switched on, else proxy accounts */
  const mode = computed<OnboardingMode>(() => chosenMode.value ?? (useStatusStore().status?.gateway?.enabled ? 'gateway' : 'proxy'))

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
    mode,
    chosenMode,
    setMode: (m: OnboardingMode) => { chosenMode.value = m },
    addresses,
    addressesLoading,
    loadAddresses,
    savePublicHost,
    dismiss: () => { dismissed.value = true },
    restore: () => { dismissed.value = false },
    markChecked: () => { checked.value = true },
  }
})
