import type { Settings } from '@/api/types'
import { ref } from 'vue'
import { settingsApi } from '@/api'
import { useDraft } from '@/composables/useDraft'
import { useStatusStore } from '@/stores/status'

/** suggested GitHub download accelerator prefix (「使用推荐镜像」) */
export const RECOMMENDED_MIRROR = 'https://ghfast.top/'

export const EMPTY_SETTINGS: Settings = {
  proxyListen: '',
  proxyPort: 1080,
  publicHost: '',
  dnsDirect: '',
  geositeUrl: '',
  geoipUrl: '',
  ruleSetDetour: 'direct',
  latencyTestUrl: '',
  exitCheckUrl: '',
  subscriptionUa: '',
  logLevel: 'warn',
  githubMirror: '',
  subscriptionBaseUrl: '',
  trustedProxies: [],
}

/** settings fields → the 系统设置 tab that holds them (?focus=<field>) */
export const FIELD_TAB: Readonly<Record<string, 'general' | 'advanced' | 'account' | 'status'>> = {
  port: 'general',
  proxyPort: 'general',
  proxyListen: 'general',
  publicHost: 'general',
  githubMirror: 'general',
  advanced: 'general',
  dnsDirect: 'advanced',
  geositeUrl: 'advanced',
  geoipUrl: 'advanced',
  ruleSetDetour: 'advanced',
  latencyTestUrl: 'advanced',
  exitCheckUrl: 'advanced',
  subscriptionUa: 'advanced',
  subscriptionBaseUrl: 'advanced',
  trustedProxies: 'advanced',
  logLevel: 'advanced',
  username: 'account',
  password: 'account',
}

/**
 * Load GET /api/settings and edit it through useDraft. Each tab edits its own fields;
 * saving always PUTs the whole object (the draft holds every field).
 */
export function useSettingsDraft() {
  const saved = ref<Settings>({ ...EMPTY_SETTINGS })
  const loaded = ref(false)
  const failed = ref(false)
  const statusStore = useStatusStore()

  async function load() {
    failed.value = false
    try {
      const { settings } = await settingsApi.get()
      saved.value = { ...EMPTY_SETTINGS, ...settings }
      loaded.value = true
    }
    catch {
      failed.value = true
    }
  }

  const d = useDraft(saved, async (v) => {
    // SettingsGeneral / SettingsAdvanced show 「设置已保存并生效」 themselves
    const { settings } = await settingsApi.save({ ...v }, { quietApply: true })
    saved.value = { ...EMPTY_SETTINGS, ...settings }
    void statusStore.load()
  })

  return { ...d, saved, loaded, failed, load }
}

/** scroll a [data-focus=<key>] element into view and flash it */
export function flashField(root: ParentNode | null | undefined, key: string): boolean {
  const el = root?.querySelector<HTMLElement>(`[data-focus="${CSS.escape(key)}"]`)
  if (!el)
    return false
  el.scrollIntoView({ behavior: 'smooth', block: 'center' })
  el.classList.remove('sy-focus-flash')
  void el.offsetWidth
  el.classList.add('sy-focus-flash')
  const input = el.querySelector<HTMLElement>('input, textarea, [tabindex]:not([tabindex="-1"])')
  input?.focus({ preventScroll: true })
  return true
}
