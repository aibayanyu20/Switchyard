import type { GatewayPreflight, GatewaySettings } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { gatewayApi } from '@/api'
import { gatewayServerIp, lanSubnetFor } from '@/utils/gateway'
import { useOnboardingStore } from './onboarding'
import { useStatusStore } from './status'

/** 旁路由 settings + host preflight, shared by the 旁路由 page, the wizard and the quick start. */
export const useGatewayStore = defineStore('gateway', () => {
  const settings = shallowRef<GatewaySettings | null>(null)
  const preflight = shallowRef<GatewayPreflight | null>(null)
  const loading = ref(false)
  const checking = ref(false)
  const saving = ref(false)
  /** false when the server predates v0.5 (404 on /gateway/*) */
  const supported = ref(true)

  async function loadSettings() {
    loading.value = true
    try {
      settings.value = (await gatewayApi.getSettings({ silent: true })).settings
      supported.value = true
    }
    catch (e) {
      if ((e as { status?: number }).status === 404)
        supported.value = false
    }
    finally {
      loading.value = false
    }
  }

  async function runPreflight() {
    checking.value = true
    try {
      preflight.value = await gatewayApi.preflight({ silent: true })
    }
    catch {}
    finally {
      checking.value = false
    }
  }

  async function ensure() {
    const jobs: Promise<void>[] = []
    if (!settings.value && !loading.value)
      jobs.push(loadSettings())
    if (!preflight.value && !checking.value)
      jobs.push(runPreflight())
    await Promise.all(jobs)
  }

  /** PUT the whole settings object (errors are shown by the http client and rethrown). */
  async function save(s: GatewaySettings) {
    saving.value = true
    try {
      const res = await gatewayApi.saveSettings(s)
      settings.value = res.settings
      preflight.value = res.preflight
      void useStatusStore().load()
      return res
    }
    finally {
      saving.value = false
    }
  }

  /** Turn the switch on/off keeping every other field as stored. */
  async function setEnabled(enabled: boolean) {
    if (!settings.value)
      await loadSettings()
    if (!settings.value)
      throw new Error('无法读取旁路由设置')
    return save({ ...settings.value, enabled })
  }

  const status = computed(() => useStatusStore().status?.gateway ?? null)
  /** IP clients use as gateway + DNS */
  const serverIp = computed(() => gatewayServerIp(
    status.value?.serverIp ? status.value : preflight.value,
    useOnboardingStore().addresses?.addresses ?? [],
  ))
  /** LAN subnet containing serverIp (from status or preflight lanCidrs); null when unknown */
  const lanSubnet = computed(() => lanSubnetFor(
    serverIp.value,
    status.value?.lanCidrs?.length ? status.value.lanCidrs : preflight.value?.lanCidrs,
  ))
  /** the host can't run gateway mode at all (not Linux) */
  const unsupportedOs = computed(() => !!preflight.value?.checks.some(c => c.id === 'os' && c.status === 'fail'))

  return { settings, preflight, loading, checking, saving, supported, status, serverIp, lanSubnet, unsupportedOs, loadSettings, runPreflight, ensure, save, setEnabled }
})
