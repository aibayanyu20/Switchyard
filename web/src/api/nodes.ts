import type { ApplyResult, BatchResponse, LatencyResult, LineError, Node, NodeBatchAction, NodeInput, Rule, SubscriptionInfo } from './types'
import { http } from './http'

export interface ParseResponse { nodes: Node[], errors: LineError[] | null, subscription?: SubscriptionInfo }

export const nodesApi = {
  list: () => http.get<{ nodes: Node[] }>('/nodes'),
  parse: (text: string) => http.post<ParseResponse>('/nodes/parse', { text }),
  import: (text: string, source: string) =>
    http.post<ParseResponse & { apply: ApplyResult }>('/nodes/import', { text, source }),
  create: (input: NodeInput) => http.post<{ node: Node, apply: ApplyResult }>('/nodes', input),
  update: (id: number, input: NodeInput) => http.put<{ node: Node, apply: ApplyResult }>(`/nodes/${id}`, input),
  remove: (id: number) => http.del<{ apply: ApplyResult }>(`/nodes/${id}`),
  /** Fetch a subscription URL server-side and preview it. */
  parseUrl: (url: string) => http.post<ParseResponse>('/nodes/parse', { url }),
  /** Fetch a subscription URL server-side and import it (source defaults to the URL host). */
  importUrl: (url: string, source: string) =>
    http.post<ParseResponse & { apply: ApplyResult }>('/nodes/import', { url, source }),
  batch: (ids: number[], action: NodeBatchAction) => http.post<BatchResponse>('/nodes/batch', { ids, action }),
  /** v0.4: replace the node's whole ordered rule list. */
  saveRules: (id: number, rules: Rule[]) => http.put<{ node: Node, apply: ApplyResult }>(`/nodes/${id}/rules`, { rules }),
  latency: (ids: number[] = []) => http.post<{ results: LatencyResult[] }>('/nodes/latency', { ids }),
}
