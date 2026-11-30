import type { RequestOptions } from './http'
import type { UpgradeMode, UpgradeSettings, UpgradeStatus, VersionInfo } from './types'
import { http } from './http'

/** 检查版本 / 一键升级 (系统设置 → 运行状态). */
export const upgradeApi = {
  /** cached release check (the server re-checks when it is older than 6 h) */
  version: (opts?: RequestOptions) => http.get<VersionInfo>('/system/version', opts),
  /** check now; 502 code "version_check_failed" when the release server cannot be reached */
  check: (opts?: RequestOptions) => http.post<VersionInfo>('/system/version/check', {}, opts),
  /**
   * 202: the upgrade helper was asked to install `version`. 409 codes: upgrade_unsupported
   * (body adds mode + command), upgrade_busy, upgrade_no_package.
   */
  start: (version?: string, opts?: RequestOptions) =>
    http.post<{ version: string, status: UpgradeStatus }>('/system/upgrade', version ? { version } : {}, opts),
  status: (opts?: RequestOptions) => http.get<UpgradeStatus>('/system/upgrade', opts),
  saveSettings: (autoUpgrade: boolean, opts?: RequestOptions) =>
    http.put<{ upgrade: UpgradeSettings, mode: UpgradeMode }>('/system/upgrade/settings', { autoUpgrade }, opts),
}
