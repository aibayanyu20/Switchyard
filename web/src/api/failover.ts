import type { FailoverStatusResponse } from './types'
import { http } from './http'

export const failoverApi = {
  /** v0.16 备用节点: which member each failover group uses right now (polled, silent). */
  status: () => http.get<FailoverStatusResponse>('/failover', { silent: true }),
}
