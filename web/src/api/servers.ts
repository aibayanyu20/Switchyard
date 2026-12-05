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
  /** 实时状态 of every server that can have one; `live` keeps the SSH sessions running (~45 s lease) */
  status: (live = true) => http.get<ServerStatusResponse>(`/servers/status${live ? '?live=1' : ''}`, { silent: true }),
  binaries: () => http.get<RelayBinaries>('/servers/binaries'),
  /** share links / QR / sing-box JSON of a node (generated or imported) */
  share: (nodeId: number) => http.get<NodeShareResponse>(`/nodes/${nodeId}/share`),
}
