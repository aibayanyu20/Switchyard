import type { ApplyResult, GatewayClientsResponse, GatewayPreflight, GatewaySettings } from './types'
import type { RequestOptions } from './http'
import { http } from './http'

/** v0.5 旁路由 (side-router / transparent gateway) mode, docs/API.md v0.5. */
export const gatewayApi = {
  getSettings: (opts?: RequestOptions) => http.get<{ settings: GatewaySettings }>('/gateway/settings', opts),
  /** Replaces the whole gateway settings object; triggers apply. */
  saveSettings: (s: GatewaySettings) => http.put<{ settings: GatewaySettings, preflight: GatewayPreflight, apply: ApplyResult }>('/gateway/settings', s),
  /** Host checks (always 200, also on non-Linux hosts). */
  preflight: (opts?: RequestOptions) => http.get<GatewayPreflight>('/gateway/preflight', opts),
  /** LAN clients seen on captured traffic that belong to no device. */
  clients: () => http.get<GatewayClientsResponse>('/gateway/clients', { silent: true }),
  /** Forget one discovered client (hide it until it is seen again). */
  dismissClient: (ip: string) => http.del<Record<string, never>>(`/gateway/clients/${encodeURIComponent(ip)}`),
}
