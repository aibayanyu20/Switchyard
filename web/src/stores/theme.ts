import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, watchEffect } from 'vue'

export type ThemeMode = 'system' | 'light' | 'dark'
const KEY = 'sy-theme'

function readMode(): ThemeMode {
  try {
    const v = localStorage.getItem(KEY)
    if (v === 'light' || v === 'dark' || v === 'system')
      return v
  }
  catch {}
  return 'system'
}

export const useThemeStore = defineStore('theme', () => {
  const mode = ref<ThemeMode>(readMode())
  const mql = window.matchMedia('(prefers-color-scheme: dark)')
  const systemDark = ref(mql.matches)
  const onChange = (e: MediaQueryListEvent) => { systemDark.value = e.matches }
  mql.addEventListener('change', onChange)
  onScopeDispose(() => mql.removeEventListener('change', onChange))

  const isDark = computed(() => mode.value === 'dark' || (mode.value === 'system' && systemDark.value))

  watchEffect(() => {
    const root = document.documentElement
    root.dataset.theme = isDark.value ? 'dark' : 'light'
    root.classList.toggle('dark', isDark.value)
    root.style.colorScheme = isDark.value ? 'dark' : 'light'
  })

  function setMode(m: ThemeMode) {
    mode.value = m
    try {
      localStorage.setItem(KEY, m)
    }
    catch {}
  }

  /** cycles 跟随系统 → 浅色 → 深色 */
  function cycle() {
    setMode(mode.value === 'system' ? 'light' : mode.value === 'light' ? 'dark' : 'system')
  }

  return { mode, isDark, setMode, cycle }
})
