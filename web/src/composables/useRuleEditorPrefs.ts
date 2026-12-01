import type { Ref } from 'vue'
import type { CodeLang } from '@/utils/ruleDocs'
import { ref, watch } from 'vue'

/** v0.16 page rules editor: 可视化 / 代码 */
export type RulesView = 'visual' | 'code'

const VIEW_KEY = 'sy.rules.view'
const LANG_KEY = 'sy.rules.lang'

function read(key: string): string | null {
  try {
    return localStorage.getItem(key)
  }
  catch {
    return null
  }
}

function write(key: string, v: string) {
  try {
    localStorage.setItem(key, v)
  }
  catch {}
}

// shared by every editor on the page (module-level, read once)
const view = ref<RulesView>(read(VIEW_KEY) === 'code' ? 'code' : 'visual')
const lang = ref<CodeLang>(read(LANG_KEY) === 'json' ? 'json' : 'yaml')
watch(view, v => write(VIEW_KEY, v))
watch(lang, v => write(LANG_KEY, v))

/**
 * The last chosen view and code language of the rules editor (per browser, localStorage
 * `sy.rules.view` / `sy.rules.lang`). Defaults: 可视化 and YAML; storage errors are ignored.
 */
export function useRuleEditorPrefs(): { view: Ref<RulesView>, lang: Ref<CodeLang> } {
  return { view, lang }
}
