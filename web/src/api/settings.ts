import type { RequestOptions } from './http'
import type { ApplyResult, ConfigVersion, Settings, UserRuleSet } from './types'
import { http } from './http'

export const settingsApi = {
  get: () => http.get<{ settings: Settings }>('/settings'),
  save: (s: Settings, opts?: RequestOptions) => http.put<{ settings: Settings, apply: ApplyResult }>('/settings', s, opts),
  /**
   * v0.9: replace only Settings.ruleSets (reads the current settings first).
   * Removing a set that a rule still uses fails with 409 code "rule_set_in_use"
   * (body: { error, code, ruleSet, refs: string[] }).
   */
  saveRuleSets: async (ruleSets: UserRuleSet[], opts?: RequestOptions) => {
    const { settings } = await settingsApi.get()
    return settingsApi.save({ ...settings, ruleSets }, opts)
  },
}

/** v0.9: 409 body of PUT /api/settings when a referenced rule set is removed. */
export interface RuleSetInUseError {
  error: string
  code: 'rule_set_in_use'
  ruleSet: string
  refs: string[]
}

export const configApi = {
  current: () => http.get<{ config: string }>('/config/current'),
  versions: () => http.get<{ versions: ConfigVersion[] }>('/config/versions'),
  version: (id: number) => http.get<{ version: ConfigVersion }>(`/config/versions/${id}`),
}
