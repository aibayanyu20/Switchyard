import type { ActivityResponse, ApplyResult, BatchResponse, Device, DeviceBatchAction, DeviceCheckResult, DeviceInput, ExplainResult, Rule } from './types'
import { http } from './http'

type DeviceResp = { device: Device, apply: ApplyResult }

export const devicesApi = {
  list: () => http.get<{ devices: Device[] }>('/devices'),
  get: (id: number) => http.get<{ device: Device }>(`/devices/${id}`),
  create: (input: DeviceInput) => http.post<DeviceResp>('/devices', input),
  update: (id: number, input: Omit<DeviceInput, 'rules'>) => http.put<DeviceResp>(`/devices/${id}`, input),
  saveRules: (id: number, rules: Rule[]) => http.put<DeviceResp>(`/devices/${id}/rules`, { rules }),
  regeneratePassword: (id: number) => http.post<DeviceResp>(`/devices/${id}/password`),
  remove: (id: number) => http.del<{ apply: ApplyResult }>(`/devices/${id}`),
  /** Probe the internet through this device's own credentials. */
  check: (id: number) => http.post<DeviceCheckResult>(`/devices/${id}/check`),
  activity: () => http.get<ActivityResponse>('/devices/activity', { silent: true }),
  batch: (ids: number[], action: DeviceBatchAction) => http.post<BatchResponse>('/devices/batch', { ids, action }),
  explain: (id: number, target: string) => http.post<ExplainResult>(`/devices/${id}/explain`, { target }),
}
