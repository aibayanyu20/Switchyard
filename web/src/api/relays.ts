import type {
  ApplyResult,
  Relay,
  RelayBinaries,
  RelayBinaryItem,
  RelayCreateInput,
  RelayDeployInput,
  RelayJob,
  RelayProbeRequest,
  RelayProbeResponse,
  RelayTestResponse,
  RelayUninstallInput,
  RelayUpdateInput,
} from './types'
import { ApiError, http } from './http'

/** 中转机 endpoints (docs/API.md v0.7). Long operations return a job to poll. */
export const relaysApi = {
  list: () => http.get<{ relays: Relay[] }>('/relays'),
  get: (id: number) => http.get<{ relay: Relay }>(`/relays/${id}`),
  /** SSH + system check; 200 even when ok=false (errors are rendered inline) */
  probe: (req: RelayProbeRequest) => http.post<RelayProbeResponse>('/relays/probe', req, { silent: true }),
  create: (input: RelayCreateInput) => http.post<{ relay: Relay, apply: ApplyResult }>('/relays', input, { silent: true }),
  /** keptNodeNames (v0.30): generated nodes a server rename left alone (named by hand) */
  update: (id: number, input: RelayUpdateInput) => http.put<{ relay: Relay, apply: ApplyResult, keptNodeNames?: string[] }>(`/relays/${id}`, input),
  /** detach = clear relayId on the nodes going through it first */
  remove: (id: number, detach = false) =>
    http.del<{ apply: ApplyResult, detached: number[] }>(`/relays/${id}${detach ? '?detach=1' : ''}`, { silent: true }),
  deploy: (id: number, input: RelayDeployInput = {}) => http.post<{ job: RelayJob }>(`/relays/${id}/deploy`, input, { silent: true }),
  uninstall: (id: number, input: RelayUninstallInput = {}) => http.post<{ job: RelayJob }>(`/relays/${id}/uninstall`, input, { silent: true }),
  test: (id: number) => http.post<RelayTestResponse>(`/relays/${id}/test`, {}),
  suggest: (id: number, nodeIds?: number[]) =>
    http.post<{ job: RelayJob }>(`/relays/${id}/suggest`, nodeIds ? { nodeIds } : {}, { silent: true }),
  job: (jobId: string) => http.get<{ job: RelayJob }>(`/relays/jobs/${encodeURIComponent(jobId)}`, { silent: true }),
  cancelJob: (jobId: string) => http.post<{ job: RelayJob }>(`/relays/jobs/${encodeURIComponent(jobId)}/cancel`, {}, { silent: true }),
  binaries: () => http.get<RelayBinaries>('/relays/binaries'),
  /** Upload an official sing-box linux tarball (raw body, not JSON). */
  uploadBinary: async (arch: string, file: Blob): Promise<{ item: RelayBinaryItem }> => {
    let res: Response
    try {
      res = await fetch(`/api/relays/binaries/${encodeURIComponent(arch)}`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/gzip', 'Accept': 'application/json' },
        body: file,
      })
    }
    catch (e) {
      throw new ApiError(0, `网络错误：${e instanceof Error ? e.message : String(e)}`)
    }
    const text = await res.text()
    let data: unknown
    try {
      data = text ? JSON.parse(text) : undefined
    }
    catch {}
    if (!res.ok) {
      const body = (typeof data === 'object' && data !== null ? data : {}) as Record<string, unknown>
      const msg = typeof body.error === 'string' ? body.error : res.status === 413 ? '文件过大' : `上传失败（HTTP ${res.status}）`
      throw new ApiError(res.status, msg, Array.isArray(body.problems) ? body.problems as string[] : [], body)
    }
    return data as { item: RelayBinaryItem }
  },
}
