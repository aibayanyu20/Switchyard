import type { ApplyResult, ClashImportPreview, LibraryConvertResult, LibrarySet, Rule, RuleMatch, RuleCheckResponse } from './types'
import { mergeRuleCheck } from '@/utils/configCheck'
import { http } from './http'

/** v0.4 global rules: one ordered list appended to every inheriting device. */
export const rulesApi = {
  getGlobal: () => http.get<{ rules: Rule[] }>('/rules/global'),
  /** v0.11 规则体检 over the global list (前置 + 后置) */
  checkGlobal: () => http.get<RuleCheckResponse>('/rules/global/check', { silent: true }).then(r => ({ findings: mergeRuleCheck(r) })),
  saveGlobal: (rules: Rule[]) => http.put<{ rules: Rule[], apply: ApplyResult }>('/rules/global', { rules }),
  /** v0.22 内置规则库: the built-in categories; updatedAt = when the community lists were last refreshed */
  library: () => http.get<{ sets: LibrarySet[], updatedAt: string }>('/rule-library'),
  /** entries containing q (at most 300): "x.com" with subdomains, "=x.com" only that host, "*x*" keyword, "/x/" regex */
  libraryEntries: (name: string, q: string) => http.get<{ entries: string[], total: number }>(`/rule-library/${encodeURIComponent(name)}?q=${encodeURIComponent(q)}`),
  /** preview only: nothing is saved */
  libraryConvert: (rules: { enabled: boolean, match: RuleMatch, target: string }[], final: string) =>
    http.post<LibraryConvertResult>('/rule-library/convert', { rules, final }),
  /** v0.11 我的规则库: split a Clash config / rule list into ordered rule sets (saves nothing) */
  importPreview: (text: string, group: string) => http.post<ClashImportPreview>('/rule-sets/import/preview', { text, group }, { silent: true }),
}
