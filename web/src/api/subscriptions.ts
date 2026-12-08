import type { AdoptResponse, Alert, ApplyResult, ExtGroup, ExtProvider, ExtRefreshResponse, ExtRule, ExternalSub, ExternalSubInput, FetchLog, ProfilePicksResponse, RelayCredentials, RuleProfile, RuleProfileInput, RuleCheckResponse, ServerExtras, SubFormat, SubPreview, Subscriber, SubscriberInput, SubscriberRenewInput, UsageBy, UsageRange, UsageRefreshResult, UsageServers, UsageSubscriberDetail, UsageSubscriberRow, UsageSummary } from './types'
import { mergeRuleCheck } from '@/utils/configCheck'
import { http } from './http'

/** v0.10 订阅用户 (docs/API.md "Subscribers"). */
export const subscribersApi = {
  list: () => http.get<Subscriber[]>('/subscribers'),
  get: (id: number) => http.get<Subscriber>(`/subscribers/${id}`),
  create: (input: SubscriberInput) => http.post<Subscriber>('/subscribers', input),
  update: (id: number, input: SubscriberInput) => http.put<Subscriber>(`/subscribers/${id}`, input),
  remove: (id: number) => http.del<void>(`/subscribers/${id}`),
  /** new token: the old URLs stop working */
  resetToken: (id: number) => http.post<Subscriber>(`/subscribers/${id}/token`),
  /** new credentials on every server (redeploys) */
  resetPassword: (id: number) => http.post<Subscriber>(`/subscribers/${id}/password`),
  renew: (id: number, input: SubscriberRenewInput) => http.post<Subscriber>(`/subscribers/${id}/renew`, input),
  preview: (id: number, target: SubFormat) => http.get<SubPreview>(`/subscribers/${id}/preview?target=${target}`),
}

/** v0.10 规则方案 */
/** v0.20: `apply` = the config apply a save triggered (devices use the profile) */
type SavedRuleProfile = RuleProfile & { apply?: ApplyResult }

export const ruleProfilesApi = {
  list: () => http.get<RuleProfile[]>('/rule-profiles'),
  create: (p: RuleProfileInput) => http.post<SavedRuleProfile>('/rule-profiles', p),
  update: (id: number, p: RuleProfileInput) => http.put<SavedRuleProfile>(`/rule-profiles/${id}`, p, { quietApply: true }),
  remove: (id: number) => http.del<void>(`/rule-profiles/${id}`),
  /** v0.11 规则体检 over the profile's merged list */
  check: (id: number) => http.get<RuleCheckResponse>(`/rule-profiles/${id}/check`, { silent: true }).then(r => ({ findings: mergeRuleCheck(r) })),
  /** v0.32: 手动选择 groups of a device-private copy as its device uses them (the saved copy) */
  picks: (id: number) => http.get<ProfilePicksResponse>(`/rule-profiles/${id}/picks`, { silent: true }),
}

/** v0.10 外部订阅 */
export const externalSubsApi = {
  list: () => http.get<ExternalSub[]>('/external-subs'),
  get: (id: number) => http.get<{ subscription: ExternalSub, groups: ExtGroup[] | null, providers: ExtProvider[] | null }>(`/external-subs/${id}`),
  /** includes the first refresh; 201 even when it failed (see `error`) */
  create: (input: ExternalSubInput) => http.post<ExtRefreshResponse>('/external-subs', input),
  update: (id: number, input: ExternalSubInput) => http.put<{ subscription: ExternalSub, apply: ApplyResult }>(`/external-subs/${id}`, input),
  remove: (id: number) => http.del<{ keptNodes: string[] | null, apply: ApplyResult }>(`/external-subs/${id}`),
  order: (ids: number[]) => http.put<ExternalSub[]>('/external-subs/order', { ids }),
  refresh: (id: number) => http.post<ExtRefreshResponse>(`/external-subs/${id}/refresh`),
  rules: (id: number) => http.get<{ rules: ExtRule[] | null, groups: ExtGroup[] | null }>(`/external-subs/${id}/rules`),
  /** '' = automatic */
  saveGroups: (id: number, targets: Record<string, string>) =>
    http.put<{ groups: ExtGroup[] | null, apply: ApplyResult }>(`/external-subs/${id}/groups`, { targets }),
}

/** v0.10 用量工作台 */
export const usageApi = {
  summary: (range: UsageRange, by: UsageBy) => http.get<UsageSummary>(`/usage/summary?range=${range}&by=${by}`, { silent: true }),
  subscribers: (range: UsageRange) => http.get<{ rows: UsageSubscriberRow[] | null, owner: { up: number, down: number } }>(`/usage/subscribers?range=${range}`, { silent: true }),
  subscriber: (id: number, range: UsageRange) => http.get<UsageSubscriberDetail>(`/usage/subscribers/${id}?range=${range}`),
  servers: (range: UsageRange) => http.get<UsageServers>(`/usage/servers?range=${range}`, { silent: true }),
  fetchLog: (subscriber?: number, limit = 50) =>
    http.get<FetchLog[]>(`/usage/fetch-log?limit=${limit}${subscriber ? `&subscriber=${subscriber}` : ''}`),
  refresh: () => http.post<{ results: UsageRefreshResult[] | null }>('/usage/refresh'),
  exportUrl: (range: UsageRange, by: UsageBy) => `/api/usage/export.csv?range=${range}&by=${by}`,
}

export const alertsApi = {
  list: (all = false) => http.get<Alert[]>(`/alerts${all ? '?all=1' : ''}`, { silent: true }),
  /** 「标记已处理」; quietHours = how long the same reminder stays quiet (server default 24) */
  resolve: (id: number, quietHours?: number) => http.post<{ quietUntil: string } | null>(`/alerts/${id}/resolve`, quietHours ? { quietHours } : {}),
}

export const serverExtrasApi = {
  list: () => http.get<Record<string, ServerExtras>>('/server-extras'),
  save: (id: number, input: Partial<ServerExtras>) => http.put<ServerExtras>(`/server-extras/${id}`, input),
  /** 接管旧安装: detect (apply false) or prepare the takeover (apply true + acmeEmail) */
  adopt: (id: number, input: { credentials?: RelayCredentials, apply: boolean, acmeEmail?: string, removeDownload?: boolean }) =>
    http.post<AdoptResponse>(`/servers/${id}/adopt`, input, { silent: true }),
}
