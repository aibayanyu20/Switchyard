import type { ActivityResponse, ApplyResult, BatchResponse, Device, DeviceBatchAction, DeviceCheckResult, DeviceInput, DeviceProfileActionResponse, EffectiveRulesResponse, ExplainResult, Rule, RuleCheckResponse } from './types'
import { mergeRuleCheck } from '@/utils/configCheck'
import { http } from './http'

type DeviceResp = { device: Device, apply: ApplyResult }

export const devicesApi = {
  list: () => http.get<{ devices: Device[] }>('/devices'),
  get: (id: number) => http.get<{ device: Device }>(`/devices/${id}`),
  create: (input: DeviceInput) => http.post<DeviceResp>('/devices', input),
  update: (id: number, input: Omit<DeviceInput, 'rules'>) => http.put<DeviceResp>(`/devices/${id}`, input),
  saveRules: (id: number, rules: Rule[]) => http.put<DeviceResp>(`/devices/${id}/rules`, { rules }),
  regeneratePassword: (id: number) => http.post<DeviceResp>(`/devices/${id}/password`),
  remove: (id: number) => http.del<{ apply: ApplyResult }>(`/devices/${id}`),
  /** Probe the internet through this device's own credentials. */
  check: (id: number) => http.post<DeviceCheckResult>(`/devices/${id}/check`),
  /** v0.16: `fast` renews the server's 15 s lease for 2 s polls (device page only) */
  activity: (opts?: { fast?: boolean }) => http.get<ActivityResponse>(opts?.fast ? '/devices/activity?fast=1' : '/devices/activity', { silent: true }),
  batch: (ids: number[], action: DeviceBatchAction) => http.post<BatchResponse>('/devices/batch', { ids, action }),
  /** v0.4: merged device → node → global list, server truth for previews. */
  effectiveRules: (id: number) => http.get<EffectiveRulesResponse>(`/devices/${id}/effective-rules`),
  /** v0.11 规则体检 over the device's effective list */
  ruleCheck: (id: number) => http.get<RuleCheckResponse>(`/devices/${id}/rule-check`, { silent: true }).then(r => ({ findings: mergeRuleCheck(r) })),
  explain: (id: number, target: string) => http.post<ExplainResult>(`/devices/${id}/explain`, { target }),
  /** v0.32: copy the shared 规则方案 this device uses into its own private copy and switch to it */
  copyProfile: (id: number) => http.post<DeviceProfileActionResponse>(`/devices/${id}/rule-profile/copy`, undefined, { quietApply: true }),
  /** v0.32: overwrite the device's private copy with the source's current content */
  recopyProfile: (id: number) => http.post<DeviceProfileActionResponse>(`/devices/${id}/rule-profile/recopy`, undefined, { quietApply: true }),
  /** v0.32: back to the shared source; the private copy is deleted (deletedProfileId) */
  revertProfile: (id: number) => http.post<DeviceProfileActionResponse>(`/devices/${id}/rule-profile/revert`, undefined, { quietApply: true }),
}
