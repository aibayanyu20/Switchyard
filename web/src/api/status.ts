import type { AddressesResponse, ApplyResult, StatusResponse } from './types'
import type { RequestOptions } from './http'
import { http } from './http'

export const statusApi = {
  get: (opts?: RequestOptions) => http.get<StatusResponse>('/status', opts),
  addresses: () => http.get<AddressesResponse>('/system/addresses'),
  apply: () => http.post<{ apply: ApplyResult }>('/apply'),
}
