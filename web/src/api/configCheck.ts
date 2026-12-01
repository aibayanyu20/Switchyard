import type { ApplyResult, ConfigCheckApplyInput, ConfigCheckResponse } from './types'
import { http } from './http'

/** v0.19 配置体检 (风险检查): every device / unknown devices / global rules / rule profile / gateway setting. */
export const configCheckApi = {
  /** pure and fast on the server (no network) */
  get: () => http.get<ConfigCheckResponse>('/config-check', { silent: true }),
  /** 一键开启: applies the setting (same validation + apply as the settings save) and returns the new check */
  apply: (input: ConfigCheckApplyInput) =>
    http.post<ConfigCheckResponse & { apply?: ApplyResult }>('/config-check/apply', input),
}
