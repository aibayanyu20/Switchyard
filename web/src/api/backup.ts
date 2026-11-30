import type { RequestOptions } from './http'
import type { AuthState, BackupInspectResult, BackupLastRestore, BackupRestoreResult, SetupLastRestore } from './types'
import { restoreFields, setupFields } from '@/utils/backup'
import { http, postForBlob, postForm } from './http'

/** 「恢复」 options; both default to on */
export interface RestoreOptions {
  /** keep this machine's network settings (listen / public / subscription address, gateway, auto-upgrade) */
  keepLocal: boolean
  /** keep the account logged in now; false = the backup's admin account */
  keepAccount: boolean
}

/**
 * fields in insertion order, then the file: the server checks the setup token / admin
 * password before storing the upload, and refuses a file that comes before them
 */
function form(fields: Record<string, string>, file: Blob): FormData {
  const f = new FormData()
  for (const [k, v] of Object.entries(fields))
    f.append(k, v)
  f.append('file', file)
  return f
}

const silent = { silent: true } as const
const setupOpts = { silent: true, noAuthRedirect: true } as const

/**
 * 系统设置 → 备份与迁移. Every call is silent: the backup cards show their own errors
 * (codes bad_admin_password, weak_password, bad_password, bad_file, too_new, token_first, applying).
 */
export const backupApi = {
  /** 200: the encrypted .sybak file (blob) and its Content-Disposition */
  export: (adminPassword: string, password: string) =>
    postForBlob('/system/backup/export', { adminPassword, password }, silent),
  inspect: (file: File, password: string) =>
    postForm<BackupInspectResult>('/system/backup/inspect', form({ password }, file), silent),
  /** 202: the data is swapped in on restart; needs the current admin password (403 bad_admin_password) */
  restore: (file: File, password: string, o: RestoreOptions, adminPassword: string) =>
    postForm<BackupRestoreResult>('/system/backup/restore', form(restoreFields(adminPassword, password, o), file), silent),
  last: (opts: RequestOptions = silent) => http.get<BackupLastRestore>('/system/backup/last', opts),
  /** drop the staged restore before the next start applies it (409 applying / busy) */
  cancelPending: () => http.del<{ cancelled: boolean }>('/system/backup/pending', silent),

  /** first run (no admin yet): same guard as /auth/setup (the setup token, sent before the file) */
  setupInspect: (file: File, password: string, token: string) =>
    postForm<BackupInspectResult>('/auth/setup/inspect', form(setupFields(token, password), file), setupOpts),
  /** first run: the account always comes from the backup */
  setupRestore: (file: File, password: string, token: string) =>
    postForm<BackupRestoreResult>('/auth/setup/restore', form(setupFields(token, password), file), setupOpts),
  /** first run, after a restart that left the instance unclaimed: why the restore failed (404 = no record) */
  setupLastRestore: () => http.get<SetupLastRestore>('/auth/setup/last-restore', setupOpts),

  /** /api/auth/state without toasts or redirects: is the restarted server back? */
  probe: () => http.get<AuthState>('/auth/state', setupOpts),
}
