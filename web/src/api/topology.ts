import type { TopologyResponse } from './types'
import { http } from './http'

export const topologyApi = {
  /** Static routing + live flows; with deviceId only that device's part. */
  get: (deviceId?: number) => http.get<TopologyResponse>(deviceId ? `/topology?device=${deviceId}` : '/topology', { silent: true }),
}
