import type { ApplyResult, BatchResponse, LatencyResult, LineError, Node, NodeBatchAction, NodeInput, Rule, SubscriptionInfo } from './types'
import { http } from './http'

export interface ParseResponse { nodes: Node[], errors: LineError[] | null, subscription?: SubscriptionInfo }

export const nodesApi = {
  list: () => http.get<{ nodes: Node[] }>('/nodes'),
  parse: (text: string) => http.post<ParseResponse>('/nodes/parse', { text }),
  /** v0.7: relayId chains every imported node through that relay */
  import: (text: string, source: string, relayId?: number | null) =>
    http.post<ParseResponse & { apply: ApplyResult }>('/nodes/import', relayId ? { text, source, relayId } : { text, source }),
  create: (input: NodeInput) => http.post<{ node: Node, apply: ApplyResult }>('/nodes', input),
  update: (id: number, input: NodeInput) => http.put<{ node: Node, apply: ApplyResult }>(`/nodes/${id}`, input),
  remove: (id: number) => http.del<{ apply: ApplyResult }>(`/nodes/${id}`),
  /** Fetch a subscription URL server-side and preview it. */
  parseUrl: (url: string, fetchServerId?: number | null) =>
    http.post<ParseResponse>('/nodes/parse', fetchServerId ? { url, fetchServerId } : { url }),
  /**
   * Fetch a subscription URL server-side and import it (source defaults to the URL host).
   * fetchServerId downloads it through that server (下载订阅经由); relayId is where the nodes go.
   */
  importUrl: (url: string, source: string, relayId?: number | null, fetchServerId?: number | null) =>
    http.post<ParseResponse & { apply: ApplyResult }>('/nodes/import', {
      url,
      source,
      ...(relayId ? { relayId } : {}),
      ...(fetchServerId ? { fetchServerId } : {}),
    }),
  /** v0.7: relayId is required for 'setRelay' */
  batch: (ids: number[], action: NodeBatchAction, relayId?: number) =>
    http.post<BatchResponse>('/nodes/batch', relayId !== undefined ? { ids, action, relayId } : { ids, action }),
  /** v0.4: replace the node's whole ordered rule list. */
  saveRules: (id: number, rules: Rule[]) => http.put<{ node: Node, apply: ApplyResult }>(`/nodes/${id}/rules`, { rules }),
  latency: (ids: number[] = []) => http.post<{ results: LatencyResult[] }>('/nodes/latency', { ids }),
}
