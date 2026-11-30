import type { ApplyResult, LibraryRuleSet, Rule } from './types'
import { http } from './http'

/** v0.4 global rules: one ordered list appended to every inheriting device. */
export const rulesApi = {
  getGlobal: () => http.get<{ rules: Rule[] }>('/rules/global'),
  saveGlobal: (rules: Rule[]) => http.put<{ rules: Rule[], apply: ApplyResult }>('/rules/global', { rules }),
  /** v0.11 规则库: built-in rule sets and whether each is in 我的规则集 */
  library: () => http.get<{ sets: LibraryRuleSet[], version: number }>('/rule-library'),
}
