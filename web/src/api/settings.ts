import type { ApplyResult, ConfigVersion, Settings } from './types'
import { http } from './http'

export const settingsApi = {
  get: () => http.get<{ settings: Settings }>('/settings'),
  save: (s: Settings) => http.put<{ settings: Settings, apply: ApplyResult }>('/settings', s),
}

export const configApi = {
  current: () => http.get<{ config: string }>('/config/current'),
  versions: () => http.get<{ versions: ConfigVersion[] }>('/config/versions'),
  version: (id: number) => http.get<{ version: ConfigVersion }>(`/config/versions/${id}`),
}
