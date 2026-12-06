import type { ApplyResult, ExplainLayer } from './types'
import { http } from './http'

/** v0.25 待处理请求: sites with no rule, blocked by one, or that could not be reached. */
export type RequestKind = 'unmatched' | 'blocked' | 'failed'
export type RequestScopeKey = 'device' | 'profile' | 'global'

export interface RequestLogSettings {
  enabled: boolean
  deviceIds: number[]
  /** also LAN clients that are no device (其他设备) */
  unknown: boolean
}

export interface RequestCategory {
  name: string
  label: string
  /** where it usually goes */
  suggest?: 'direct' | 'proxy' | 'block' | 'ai'
}

export interface RequestHost {
  host: string
  port?: number
  network?: string
  ip?: string
  hits: number
  lastSeen: string
}

export interface RequestSite {
  /** 0 = 其他设备 */
  deviceId: number
  deviceName: string
  kind: RequestKind
  site: string
  isIp: boolean
  hits: number
  firstSeen: string
  lastSeen: string
  source?: string
  /** '' = the default exit with its 备用节点 */
  outbound: string
  rule?: string
  error?: string
  hosts: RequestHost[]
  hostCount: number
  category?: RequestCategory
}

export interface RequestList {
  settings: RequestLogSettings
  reading: boolean
  sites: RequestSite[]
  truncated: boolean
  ignored: string[]
}

export interface RequestScope {
  scope: RequestScopeKey
  id?: number
  name?: string
  devices: string[]
  subscribers: number
  categories: { name: string, label: string, outbound: string }[]
  /** v0.32 (scope 'profile'): the device's private copy — a rule put there reaches this device only */
  private?: boolean
}

export interface RequestInspect {
  host: string
  now: { layer: ExplainLayer, outbound: string, note: string, reason: string, why?: string }
  ip?: string
  dnsError?: string
  china: boolean | null
  category?: RequestCategory
  scopes: RequestScope[]
}

export interface RequestItem {
  deviceId: number
  kind: RequestKind
  host: string
  exact: boolean
  scope: RequestScopeKey
  category: string
  target: string
}

export interface RequestChange {
  scope: RequestScopeKey
  id?: number
  name?: string
  devices: string[]
  subscribers: number
  /** item: index in the request */
  items: { item: number, host: string, exact: boolean, note: string, outbound: string, warning?: string }[]
}

export const requestsApi = {
  list: (silent = false) => http.get<RequestList>('/requests', { silent }),
  saveSettings: (s: RequestLogSettings) => http.put<{ settings: RequestLogSettings }>('/requests/settings', s),
  ignore: (sites: string[]) => http.post<unknown>('/requests/ignore', { sites }),
  unignore: (site: string) => http.del<unknown>(`/requests/ignore/${encodeURIComponent(site)}`),
  clear: (kind?: RequestKind) => http.del<unknown>(`/requests${kind ? `?kind=${kind}` : ''}`),
  inspect: (deviceId: number, host: string) => http.post<RequestInspect>('/requests/inspect', { deviceId, host }),
  preview: (items: RequestItem[]) => http.post<{ changes: RequestChange[] }>('/requests/rules', { items, dryRun: true }),
  apply: (items: RequestItem[]) => http.post<{ changes: RequestChange[], apply: ApplyResult }>('/requests/rules', { items }),
}
