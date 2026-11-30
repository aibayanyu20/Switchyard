import type { SimulateResponse, SimVia, TopologyResponse } from './types'
import { http } from './http'

export const topologyApi = {
  /** Static routing + live flows; with deviceId only that device's part. */
  /** v0.11 模拟请求: up to 8 targets for one device (errors shown inline by the caller). */
  simulate: (deviceId: number, targets: string[], via?: SimVia) =>
    http.post<SimulateResponse>('/simulate', { deviceId, targets, via }, { silent: true }),
  get: (deviceId?: number) => http.get<TopologyResponse>(deviceId ? `/topology?device=${deviceId}` : '/topology', { silent: true }),
}
