import type { ApplyResult, ClashImportPreview, LibraryRuleSet, Rule, RuleCheckResponse } from './types'
import { mergeRuleCheck } from '@/utils/configCheck'
import { http } from './http'

/** v0.4 global rules: one ordered list appended to every inheriting device. */
export const rulesApi = {
  getGlobal: () => http.get<{ rules: Rule[] }>('/rules/global'),
  /** v0.11 规则体检 over the global list (前置 + 后置) */
  checkGlobal: () => http.get<RuleCheckResponse>('/rules/global/check', { silent: true }).then(r => ({ findings: mergeRuleCheck(r) })),
  saveGlobal: (rules: Rule[]) => http.put<{ rules: Rule[], apply: ApplyResult }>('/rules/global', { rules }),
  /** v0.11 规则库: built-in rule sets and whether each is in 我的规则集 */
  library: () => http.get<{ sets: LibraryRuleSet[], version: number }>('/rule-library'),
  /** v0.11 我的规则库: split a Clash config / rule list into ordered rule sets (saves nothing) */
  importPreview: (text: string, group: string) => http.post<ClashImportPreview>('/rule-sets/import/preview', { text, group }, { silent: true }),
}
