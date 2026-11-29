import type { ComputedRef } from 'vue'
import { defineStore } from 'pinia'
import { computed, ref, watch } from 'vue'

export type SiderMode = 'open' | 'rail'

interface Prefs { advanced: boolean }

const PREFS_KEY = 'sy-prefs'
const SIDER_KEY = 'sy-sider'

function readPrefs(): Prefs {
  try {
    const v = JSON.parse(localStorage.getItem(PREFS_KEY) ?? 'null') as Partial<Prefs> | null
    return { advanced: !!v?.advanced }
  }
  catch {
    return { advanced: false }
  }
}

function readSider(): SiderMode | null {
  try {
    const v = localStorage.getItem(SIDER_KEY)
    return v === 'open' || v === 'rail' ? v : null
  }
  catch {
    return null
  }
}

/** Per-browser UI preferences: 显示高级功能 (sy-prefs) and the sidebar mode (sy-sider). */
export const usePrefsStore = defineStore('prefs', () => {
  const advanced = ref(readPrefs().advanced)
  /** null = never toggled (layout picks the breakpoint default) */
  const sider = ref<SiderMode | null>(readSider())

  watch(advanced, (v) => {
    try {
      localStorage.setItem(PREFS_KEY, JSON.stringify({ advanced: v }))
    }
    catch {}
  })

  function setAdvanced(v: boolean) {
    advanced.value = v
  }

  function setSider(m: SiderMode) {
    sider.value = m
    try {
      localStorage.setItem(SIDER_KEY, m)
    }
    catch {}
  }

  return { advanced, sider, setAdvanced, setSider }
})

/**
 * Whether to show advanced features: the global 显示高级功能 switch, or forced on when the
 * page's data already uses them (`uses`, e.g. a node with rules). Call inside setup().
 */
export function useAdvanced(uses?: () => boolean): ComputedRef<boolean> {
  const prefs = usePrefsStore()
  return computed(() => prefs.advanced || !!uses?.())
}

/** true when advanced features are shown only because the data uses them (show the 「检测到你用了高级规则…」 caption once). */
export function useAdvancedForced(uses: () => boolean): ComputedRef<boolean> {
  const prefs = usePrefsStore()
  return computed(() => !prefs.advanced && uses())
}
