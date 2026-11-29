import type { AddressesResponse } from '@/api/types'
import type { OnboardingMode } from '@/components/onboarding/onboarding'
import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'
import { settingsApi, statusApi } from '@/api'
import { useStatusStore } from './status'

const KEY = 'sy-onboarding'

/** v0.8 shape. Older versions also stored checked / skipNodes / mode: read, then dropped. */
interface Persisted {
  /** user hid the getting-started card for good (after 全部就绪 → 收起) */
  dismissed: boolean
  /** user chose to continue without nodes */
  skippedNodes: boolean
  /** 「稍后再说」: shown as a one-line strip */
  collapsed: boolean
}

function read(): Persisted {
  const def: Persisted = { dismissed: false, skippedNodes: false, collapsed: false }
  try {
    const raw = localStorage.getItem(KEY)
    if (!raw)
      return def
    const v = JSON.parse(raw) as Partial<Persisted> & { skipNodes?: boolean }
    return {
      dismissed: !!v.dismissed,
      skippedNodes: !!(v.skippedNodes ?? v.skipNodes),
      collapsed: !!v.collapsed,
    }
  }
  catch {
    return def
  }
}

/** Getting-started progress (per browser) and helpers shared by the guided UI. */
export const useOnboardingStore = defineStore('onboarding', () => {
  const initial = read()
  const dismissed = ref(initial.dismissed)
  const skipNodes = ref(initial.skippedNodes)
  const collapsed = ref(initial.collapsed)

  watch([dismissed, skipNodes, collapsed], () => {
    try {
      localStorage.setItem(KEY, JSON.stringify({ dismissed: dismissed.value, skippedNodes: skipNodes.value, collapsed: collapsed.value }))
    }
    catch {}
  })

  /** a check passed in this tab (the server's lastCheck is the durable truth) */
  const checked = ref(false)
  /** the access method last used in this tab (wizard default); not persisted */
  const chosenMode = ref<OnboardingMode | null>(null)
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
    // the auto-detected save is silent; a manual change shows its own undo toast
    await settingsApi.save({ ...settings, publicHost: host.trim() }, { quietApply: true })
    await useStatusStore().load()
  }

  return {
    dismissed,
    checked,
    skipNodes,
    collapsed,
    mode,
    chosenMode,
    setMode: (m: OnboardingMode) => { chosenMode.value = m },
    addresses,
    addressesLoading,
    loadAddresses,
    savePublicHost,
    dismiss: () => { dismissed.value = true },
    restore: () => { dismissed.value = false; collapsed.value = false },
    collapse: () => { collapsed.value = true },
    expand: () => { collapsed.value = false },
    markChecked: () => { checked.value = true },
  }
})
