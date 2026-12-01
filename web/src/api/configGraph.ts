import type { ConfigGraphResponse, GraphSubjectKey } from './types'
import { graphQuery } from '@/utils/configGraph'
import { http } from './http'

/** v0.19 配置拓扑 · 规则走向: one subject's rules → exits → lines, with DNS and findings. */
export const configGraphApi = {
  get: (subject: GraphSubjectKey) => http.get<ConfigGraphResponse>(`/config-graph?${graphQuery(subject)}`, { silent: true }),
}
