import type {
  AdoptResponse,
  ApplyResult,
  NodeShareResponse,
  RelayBinaries,
  RelayCredentials,
  RelayDeployInput,
  RelayJob,
  RelayProbeRequest,
  RelayProbeResponse,
  RelayUninstallInput,
  Server,
  ServerCatalog,
  ServerCreateInput,
  ServerInfo,
  ServerPingNowResponse,
  ServerPingSettings,
  ServerRealityCheckResponse,
  ServerStatusResponse,
  ServerTestResponse,
  ServerUpdateInput,
} from './types'
import { http } from './http'

/**
 * 我的服务器 endpoints (docs/API.md v0.9). Same records and jobs as
 * relaysApi (the /api/relays routes are aliases); errors carry body.code
 * (server_exists, inbound_in_use, relay_in_use, secrets_lost, …).
 */
export const serversApi = {
  list: () => http.get<{ servers: Server[] }>('/servers'),
  get: (id: number) => http.get<{ server: Server }>(`/servers/${id}`),
  catalog: () => http.get<ServerCatalog>('/servers/catalog'),
  /** SSH + system + port + Reality-target check; 200 even when ok=false */
  probe: (req: RelayProbeRequest) => http.post<RelayProbeResponse>('/servers/probe', req, { silent: true }),
  /** v0.28: look for an old Trojan install on a machine without a record (after a successful probe) */
  detectLegacy: (req: RelayProbeRequest) => http.post<AdoptResponse>('/servers/legacy', req, { silent: true }),
  create: (input: ServerCreateInput) => http.post<{ server: Server, apply: ApplyResult }>('/servers', input, { silent: true }),
  /** v0.11: purchase / expiry / renewal notes; never marks the server as changed */
  saveInfo: (id: number, info: ServerInfo) => http.put<{ server: Server }>(`/servers/${id}/info`, info, { silent: true }),
  update: (id: number, input: ServerUpdateInput) =>
    http.put<{ server: Server, apply: ApplyResult, keptNodeNames?: string[] }>(`/servers/${id}`, input, { silent: true }),
  remove: (id: number, detach = false) =>
    http.del<{ apply: ApplyResult, detached: number[] }>(`/servers/${id}${detach ? '?detach=1' : ''}`, { silent: true }),
  deploy: (id: number, input: RelayDeployInput = {}) => http.post<{ job: RelayJob }>(`/servers/${id}/deploy`, input, { silent: true }),
  uninstall: (id: number, input: RelayUninstallInput = {}) => http.post<{ job: RelayJob }>(`/servers/${id}/uninstall`, input, { silent: true }),
  test: (id: number) => http.post<ServerTestResponse>(`/servers/${id}/test`, {}),
  realityCheck: (id: number, targets: string[], credentials?: RelayCredentials) =>
    http.post<ServerRealityCheckResponse>(`/servers/${id}/reality-check`, { targets, credentials }, { silent: true }),
  job: (jobId: string) => http.get<{ job: RelayJob }>(`/servers/jobs/${encodeURIComponent(jobId)}`, { silent: true }),
  cancelJob: (jobId: string) => http.post<{ job: RelayJob }>(`/servers/jobs/${encodeURIComponent(jobId)}/cancel`, {}, { silent: true }),
  /**
   * 实时状态 + 延迟 of every server that can have one: the HTTP fallback of the live topics servers /
   * serverPing (the page gets both pushed over /api/live). v0.33: `?live=1` says someone is looking
   * (like a subscribed topic does): the servers report every 3 s instead of 30 s, and the panel
   * logs in over SSH for those without 状态上报. Only the fallback calls it, so always with it.
   */
  status: () => http.get<ServerStatusResponse>('/servers/status?live=1', { silent: true }),
  /** v0.33 「立即测」: one extra latency round now for `ids` (none = every server), answered when it is done (≤ 30 s) */
  ping: (ids?: number[]) => http.post<ServerPingNowResponse>('/servers/ping', ids?.length ? { ids } : {}, { silent: true }),
  /** v0.33 how often the scheduled latency rounds run (30 or 60 minutes) */
  pingSettings: () => http.get<ServerPingSettings>('/servers/ping/settings', { silent: true }),
  setPingSettings: (everyMin: number) => http.put<ServerPingSettings>('/servers/ping/settings', { everyMin }, { silent: true }),
  binaries: () => http.get<RelayBinaries>('/servers/binaries'),
  /** share links / QR / sing-box JSON of a node (generated or imported) */
  share: (nodeId: number) => http.get<NodeShareResponse>(`/nodes/${nodeId}/share`),
}
