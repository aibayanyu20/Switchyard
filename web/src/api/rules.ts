import type { ApplyResult, Rule } from './types'
import { http } from './http'

/** v0.4 global rules: one ordered list appended to every inheriting device. */
export const rulesApi = {
  getGlobal: () => http.get<{ rules: Rule[] }>('/rules/global'),
  saveGlobal: (rules: Rule[]) => http.put<{ rules: Rule[], apply: ApplyResult }>('/rules/global', { rules }),
}
