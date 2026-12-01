import type { ConfigCheckApplyInput, ConfigCheckResponse, ConfigCheckSummary, Finding } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { configCheckApi } from '@/api'
import { useGatewayStore } from '@/stores/gateway'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { attentionCount, summarize } from '@/utils/configCheck'

/**
 * v0.19 配置体检: the last GET /api/config-check result, shared by the 风险检查 tab
 * (配置拓扑 page, its tab badge) and the 首页 line. The check is fast and pure on the
 * server, so callers simply load() when they mount; ensure() skips a fresh result.
 */
export const useConfigCheckStore = defineStore('configCheck', () => {
  const data = shallowRef<ConfigCheckResponse | null>(null)
  const loading = ref(false)
  const error = ref('')
  let loadedAt = 0
  let seq = 0

  const findings = computed<Finding[]>(() => data.value?.findings ?? [])
  const summary = computed<ConfigCheckSummary>(() => data.value?.summary ?? summarize(findings.value))
  /** danger + warn: the 风险检查 badge and the 首页 line */
  const attention = computed(() => attentionCount(data.value ? summary.value : null))

  function set(r: ConfigCheckResponse) {
    data.value = { ...r, findings: r.findings ?? [], summary: r.summary ?? summarize(r.findings ?? []) }
    loadedAt = Date.now()
    error.value = ''
  }

  async function load() {
    const my = ++seq
    loading.value = true
    try {
      const r = await configCheckApi.get()
      if (my === seq)
        set(r)
    }
    catch (e) {
      if (my === seq)
        error.value = e instanceof Error && e.message ? `检查失败：${e.message}` : '检查失败，请稍后再试'
    }
    finally {
      if (my === seq)
        loading.value = false
    }
  }

  /** load unless a result younger than maxAgeMs is already here */
  async function ensure(maxAgeMs = 30_000) {
    if (data.value && Date.now() - loadedAt < maxAgeMs)
      return
    await load()
  }

  /** 一键开启: the server applies the setting and answers the new check (errors propagate) */
  async function apply(input: ConfigCheckApplyInput) {
    const r = await configCheckApi.apply(input)
    seq++
    loading.value = false
    set(r)
    // the setting changed on the server: refresh the cached copies, or the next full-replacement
    // save from them (gateway.setEnabled, the profile editor) would turn it back off
    if (input.action === 'gateway.dnsIPv4Only') {
      const gw = useGatewayStore()
      if (gw.settings)
        gw.settings = { ...gw.settings, dnsIpv4Only: true }
    }
    else if (input.action === 'profile.geoipNoResolve') {
      const subs = useSubscriptionsStore()
      if (subs.loaded.profiles)
        await subs.loadProfiles().catch(() => {})
    }
    return r
  }

  return { data, loading, error, findings, summary, attention, load, ensure, apply }
})
