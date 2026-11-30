import type { AuthState, BackupCounts, BackupInspectResult, BackupLastRestore, BackupManifest, BackupPendingRestore, BackupRestoreResult, UpgradeMode } from '@/api/types'

/** 备份与迁移: pure helpers (error texts, manifest summary, file names, the restore state machine). */

export const BACKUP_EXT = '.sybak'
/** the server refuses larger uploads */
export const BACKUP_MAX_BYTES = 512 * 1024 * 1024
export const BACKUP_MIN_PASSWORD = 8

// ---------------------------------------------------------------------------
// errors
// ---------------------------------------------------------------------------

export const BAD_PASSWORD_TEXT = '密码不对，或者文件已损坏'
export const BAD_FILE_TEXT = '这不是 Switchyard 的备份文件（.sybak），或者文件不完整'
export const TOO_NEW_TEXT = '这个备份来自更新的版本，请先把本机升级到同版本或更新'

/** the parts of an ApiError the texts depend on */
export interface ErrorLike {
  status: number
  code: string
  message: string
  retryAfter?: number
}

/** which form field an error belongs to ("general" = shown above the button) */
export type BackupErrorField = 'adminPassword' | 'password' | 'file' | 'token' | 'general'

/** error from any backup endpoint → the field it is about and a Chinese sentence */
export function backupError(e: ErrorLike): { field: BackupErrorField, text: string } {
  switch (e.code) {
    case 'bad_admin_password':
      return { field: 'adminPassword', text: '当前管理员密码不对' }
    case 'weak_password':
      return { field: 'password', text: `备份密码至少 ${BACKUP_MIN_PASSWORD} 位` }
    case 'bad_password':
      return { field: 'password', text: BAD_PASSWORD_TEXT }
    case 'bad_file':
      return { field: 'file', text: BAD_FILE_TEXT }
    case 'too_new':
      // the server names the version: 「这个备份来自更新的版本 vX，…」
      return { field: 'file', text: e.message && /[一-鿿]/.test(e.message) ? e.message : TOO_NEW_TEXT }
    case 'token_invalid':
      return { field: 'token', text: '设置链接无效，请用安装时终端里显示的链接打开' }
    case 'token_expired':
      return { field: 'token', text: '设置链接已过期，请在服务器上重新生成' }
    case 'token_first':
      return { field: 'general', text: '上传时没有带上设置链接，请刷新页面重试' }
    case 'applying':
      return { field: 'general', text: '恢复正在应用中，无法取消' }
    case 'busy':
      return { field: 'general', text: e.message || '另一个恢复正在进行，请稍后再试' }
  }
  if (e.status === 0)
    return { field: 'general', text: '连不上服务器，请确认 Switchyard 正在运行' }
  if (e.status === 413)
    return { field: 'file', text: '文件太大：备份文件最大 512 MB' }
  if (e.status === 429)
    return { field: 'general', text: `尝试次数太多，请 ${e.retryAfter ?? 60} 秒后再试` }
  if (e.status === 404 || e.status === 405)
    return { field: 'general', text: '当前运行的 Switchyard 版本还不支持备份与迁移，请先升级' }
  return { field: 'general', text: e.message || `操作失败（HTTP ${e.status}）` }
}

// ---------------------------------------------------------------------------
// export form
// ---------------------------------------------------------------------------

export interface ExportInput {
  adminPassword: string
  password: string
  confirm: string
}

export interface ExportErrors {
  adminPassword: string
  password: string
  confirm: string
}

export function validateExport(v: ExportInput): ExportErrors {
  return {
    adminPassword: v.adminPassword ? '' : '请输入当前管理员密码',
    password: !v.password
      ? '请设置备份密码'
      : v.password.length < BACKUP_MIN_PASSWORD ? `至少 ${BACKUP_MIN_PASSWORD} 位` : '',
    confirm: v.password && v.confirm !== v.password ? '两次输入的密码不一样' : '',
  }
}

export function hasErrors(e: object): boolean {
  return Object.values(e).some(v => !!v)
}

// ---------------------------------------------------------------------------
// file names
// ---------------------------------------------------------------------------

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

/** local time as YYYYMMDD-HHMM */
export function stamp(d: Date): string {
  return `${d.getFullYear()}${pad(d.getMonth() + 1)}${pad(d.getDate())}-${pad(d.getHours())}${pad(d.getMinutes())}`
}

/** name used when the server sends no usable Content-Disposition */
export function fallbackBackupName(now: Date, hostname = ''): string {
  const host = hostname.replace(/[^\w.-]+/g, '-').replace(/^-+|-+$/g, '')
  return `switchyard-backup-${host ? `${host}-` : ''}${stamp(now)}${BACKUP_EXT}`
}

/** a file name safe to hand to <a download> (no directories, no control characters) */
function safeName(name: string): string {
  // eslint-disable-next-line no-control-regex
  const base = name.split(/[/\\]/).pop()!.replace(/[\u0000-\u001F\u007F"]/g, '').trim()
  return base === '.' || base === '..' ? '' : base
}

/**
 * The file name from a Content-Disposition header: RFC 5987 filename*= wins over
 * filename=. "" when there is none.
 */
export function filenameFromDisposition(header: string | null | undefined): string {
  if (!header)
    return ''
  const star = /filename\*\s*=\s*([^;]+)/i.exec(header)
  if (star) {
    let v = star[1]!.trim().replace(/^"|"$/g, '')
    const m = /^[\w!#$%&+^`{}~-]*'[^']*'(.*)$/.exec(v)
    if (m)
      v = m[1]!
    try {
      const name = safeName(decodeURIComponent(v))
      if (name)
        return name
    }
    catch {}
  }
  const quoted = /filename\s*=\s*"((?:[^"\\]|\\.)*)"/i.exec(header)
  if (quoted)
    return safeName(quoted[1]!.replace(/\\(.)/g, '$1'))
  const bare = /filename\s*=\s*([^;\s]+)/i.exec(header)
  return bare ? safeName(bare[1]!) : ''
}

/** does the picked file look like a backup? ("" = fine, otherwise why not) */
export function checkBackupFile(f: { name: string, size: number } | null | undefined): string {
  if (!f)
    return '请选择备份文件'
  if (f.size === 0)
    return '这个文件是空的'
  if (f.size > BACKUP_MAX_BYTES)
    return '文件太大：备份文件最大 512 MB'
  if (!f.name.toLowerCase().endsWith(BACKUP_EXT))
    return `请选择 Switchyard 导出的 ${BACKUP_EXT} 备份文件`
  return ''
}

/** 1.2 MB / 340 KB */
export function fileSizeText(bytes: number): string {
  if (bytes >= 1024 * 1024)
    return `${(bytes / 1024 / 1024).toFixed(1)} MB`
  if (bytes >= 1024)
    return `${Math.max(1, Math.round(bytes / 1024))} KB`
  return `${bytes} B`
}

// ---------------------------------------------------------------------------
// manifest
// ---------------------------------------------------------------------------

/** RFC 3339 → local "YYYY-MM-DD HH:mm" ("—" when unusable) */
export function backupTimeText(iso: string): string {
  const d = new Date(iso)
  if (!iso || Number.isNaN(d.getTime()) || d.getFullYear() < 2000)
    return '—'
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`
}

const COUNT_LABELS: [keyof BackupCounts, string][] = [
  ['servers', '台服务器'],
  ['nodes', '个节点'],
  ['devices', '台设备'],
  ['subscribers', '个订阅用户'],
  ['externalSubs', '个外部订阅'],
  ['globalRules', '条全局规则'],
]

/** ["3 台服务器", "12 个节点", …]; missing counts read as 0 */
export function countParts(c: Partial<BackupCounts> | null | undefined): string[] {
  return COUNT_LABELS.map(([k, label]) => `${Number(c?.[k] ?? 0) || 0} ${label}`)
}

/** rows for the 「检查备份」 result */
export function manifestRows(m: BackupManifest): { label: string, value: string }[] {
  return [
    { label: '来自', value: m.hostname || '未知机器' },
    { label: '版本', value: m.appVersion || '未知' },
    { label: '备份时间', value: backupTimeText(m.createdAt) },
    { label: '内容', value: countParts(m.counts).join(' · ') },
  ]
}

/** one line: 「来自 vps-1（v0.14.0），2026-11-30 12:00 备份」 */
export function manifestSummary(m: BackupManifest): string {
  const ver = m.appVersion ? `（${m.appVersion}）` : ''
  return `来自 ${m.hostname || '未知机器'}${ver}，${backupTimeText(m.createdAt)} 备份`
}

// ---------------------------------------------------------------------------
// restore request
// ---------------------------------------------------------------------------

/**
 * The text fields of POST /system/backup/restore, in the order they are sent: the
 * current admin password first (the server checks it before storing the upload);
 * the file is appended after these.
 */
export function restoreFields(adminPassword: string, password: string, o: { keepLocal: boolean, keepAccount: boolean }): Record<string, string> {
  return {
    adminPassword,
    password,
    keepLocal: o.keepLocal ? '1' : '0',
    keepAccount: o.keepAccount ? '1' : '0',
  }
}

/** the first-run restore / inspect fields: the setup token first (the server refuses a file before it) */
export function setupFields(token: string, password: string): Record<string, string> {
  return { token, password }
}

/** 「已经准备好从 vps-1 的备份恢复，重启 Switchyard 后生效」 for a staged restore */
export function pendingRestoreText(p: BackupPendingRestore | null | undefined): { title: string, detail: string } {
  const from = p?.from || '另一台机器'
  const parts: string[] = []
  if (p?.createdAt)
    parts.push(`备份时间 ${backupTimeText(p.createdAt)}`)
  if (p?.appVersion)
    parts.push(`版本 ${p.appVersion}`)
  return {
    title: `已经准备好从 ${from} 的备份恢复，重启 Switchyard 后生效`,
    detail: `${parts.length ? `${parts.join(' · ')}。` : ''}下次重启（包括升级和服务器重启）时会用这个备份替换本机全部数据；不想恢复了就取消。`,
  }
}

// ---------------------------------------------------------------------------
// restore state machine
// ---------------------------------------------------------------------------

export type RestorePhase =
  | 'idle' // pick file + password
  | 'inspecting' // 检查备份 running
  | 'inspected' // manifest shown, options + 恢复
  | 'restoring' // upload + restore request running
  | 'restarting' // 202 restarting: waiting for the server to come back
  | 'back' // the restored server answers: go to /login
  | 'manual' // 202 but nothing restarts it: the user restarts Switchyard
  | 'timeout' // the server did not come back in time
  | 'failed' // first run: the server came back still unclaimed — the restore was rolled back

export interface RestoreState {
  phase: RestorePhase
  inspect: BackupInspectResult | null
  result: BackupRestoreResult | null
  /** error of the last inspect / restore ("" = none) */
  error: string
  errorField: BackupErrorField | ''
  /** ms timestamp when waiting for the restart began */
  waitSince: number | null
  /** the API stopped answering at least once since then */
  sawDown: boolean
  /** 'failed': why, when the server said ("" = unknown) */
  failure: string
}

export type RestoreEvent =
  | { type: 'inspect' }
  | { type: 'inspected', result: BackupInspectResult }
  | { type: 'restore' }
  | { type: 'accepted', result: BackupRestoreResult, now: number }
  | { type: 'error', error: ErrorLike }
  | { type: 'poll', state: Pick<AuthState, 'setup' | 'loggedIn'> | null, now: number }
  /** manual mode: 「我已经重启了」 */
  | { type: 'restarted', now: number }
  /** file or password changed: back to the start */
  | { type: 'reset' }
  /** 'failed': the reason from GET /auth/setup/last-restore */
  | { type: 'failure', error: string }
  /** the staged restore was cancelled (manual / timeout): back to the start */
  | { type: 'cancelled' }

/** how long the restart may take */
export const RESTORE_RESTART_TIMEOUT_MS = 120_000
/** an answer this soon after the request may still be the old process */
export const RESTORE_MIN_WAIT_MS = 3_000
/**
 * still unclaimed this long after the request without a seen outage: not the old
 * process any more (it exits half a second after answering), so the restore failed
 */
export const RESTORE_FAILED_WAIT_MS = 15_000

export function initialRestore(): RestoreState {
  return { phase: 'idle', inspect: null, result: null, error: '', errorField: '', waitSince: null, sawDown: false, failure: '' }
}

export function isBusyPhase(p: RestorePhase): boolean {
  return p === 'inspecting' || p === 'restoring' || p === 'restarting'
}

/** the restore was sent: the form is gone and the dialog cannot be dismissed until it ends */
export function isAfterRestore(p: RestorePhase): boolean {
  return p === 'restarting' || p === 'back' || p === 'manual' || p === 'timeout' || p === 'failed'
}

/** next state; events that do not fit the current phase are ignored */
export function restoreStep(s: RestoreState, ev: RestoreEvent): RestoreState {
  switch (ev.type) {
    case 'reset':
      return isAfterRestore(s.phase) || isBusyPhase(s.phase) ? s : initialRestore()
    case 'cancelled':
      return isBusyPhase(s.phase) || s.phase === 'back' || s.phase === 'failed' ? s : initialRestore()
    case 'failure':
      return s.phase === 'failed' ? { ...s, failure: ev.error } : s
    case 'inspect':
      if (s.phase !== 'idle' && s.phase !== 'inspected')
        return s
      return { ...initialRestore(), phase: 'inspecting' }
    case 'inspected':
      if (s.phase !== 'inspecting')
        return s
      return { ...s, phase: 'inspected', inspect: ev.result, error: '', errorField: '' }
    case 'restore':
      if (s.phase !== 'inspected' || !s.inspect?.compatible)
        return s
      return { ...s, phase: 'restoring', error: '', errorField: '' }
    case 'accepted':
      if (s.phase !== 'restoring')
        return s
      return ev.result.restarting
        ? { ...s, phase: 'restarting', result: ev.result, waitSince: ev.now, sawDown: false }
        : { ...s, phase: 'manual', result: ev.result }
    case 'error': {
      if (s.phase !== 'inspecting' && s.phase !== 'restoring')
        return s
      const { field, text } = backupError(ev.error)
      // a failed restore keeps the inspected manifest (a wrong password resets to the start)
      const keep = s.phase === 'restoring' && field !== 'password' && field !== 'file'
      return { ...s, phase: keep ? 'inspected' : 'idle', inspect: keep ? s.inspect : null, error: text, errorField: field }
    }
    case 'restarted':
      if (s.phase !== 'manual' && s.phase !== 'timeout')
        return s
      return { ...s, phase: 'restarting', waitSince: ev.now, sawDown: false }
    case 'poll': {
      if (s.phase !== 'restarting')
        return s
      const since = s.waitSince ?? ev.now
      if (!ev.state) {
        if (ev.now - since > RESTORE_RESTART_TIMEOUT_MS)
          return { ...s, phase: 'timeout', sawDown: true }
        return { ...s, sawDown: true, waitSince: since }
      }
      // Still unclaimed after the restart: a first-run restore that failed and was
      // rolled back (a restored instance always has an admin; so does a rolled-back
      // claimed one). Before an outage was seen, only once the old process must be gone.
      if (!ev.state.setup) {
        if (s.sawDown || ev.now - since >= RESTORE_FAILED_WAIT_MS)
          return { ...s, phase: 'failed', waitSince: since }
        return { ...s, waitSince: since }
      }
      // the restarted process: no sessions survive, and an admin exists (setup done)
      const fresh = !ev.state.loggedIn
      if (s.sawDown || (fresh && ev.now - since >= RESTORE_MIN_WAIT_MS))
        return { ...s, phase: 'back', waitSince: since }
      if (ev.now - since > RESTORE_RESTART_TIMEOUT_MS)
        return { ...s, phase: 'timeout', waitSince: since }
      return { ...s, waitSince: since }
    }
  }
}

/** how to restart Switchyard by hand, by install mode */
export function restartCommand(mode: UpgradeMode): string {
  switch (mode) {
    case 'docker':
      return 'docker compose restart'
    case 'panel':
    case 'systemd-legacy':
      return 'sudo systemctl restart switchyard'
    default:
      return ''
  }
}

/** one line for the restart phases */
export function restorePhaseText(s: RestoreState, opts: { backupAccount: boolean }): string {
  switch (s.phase) {
    case 'restoring':
      return '正在上传并恢复备份…'
    case 'restarting':
      return s.sawDown ? '正在重启…' : '正在应用备份，马上重启…'
    case 'back':
      return opts.backupAccount ? '恢复完成，请用备份里的管理员账号登录' : '恢复完成，请重新登录'
    case 'manual':
      return s.result?.message || '备份已准备好，请手动重启 Switchyard 完成恢复'
    case 'timeout':
      return '等了 2 分钟服务还没有恢复：请到服务器上查看 Switchyard 是否在运行'
    case 'failed':
      return '恢复没有成功，已回到初始状态'
    default:
      return ''
  }
}

// ---------------------------------------------------------------------------
// 「上次恢复」 notice after logging in again
// ---------------------------------------------------------------------------

/** localStorage key: restoredAt of the last restore already shown */
export const BACKUP_SEEN_KEY = 'sy-backup-restore-seen'
/** older restores are not news any more (a browser that never saw it) */
export const RESTORE_NOTICE_MAX_AGE_MS = 7 * 24 * 3600_000

export interface RestoreNotice {
  ok: boolean
  text: string
}

/** what to show for GET /api/system/backup/last, or null (nothing new) */
export function restoreNotice(last: BackupLastRestore | null | undefined, seen: string | null, now: number): RestoreNotice | null {
  if (!last?.restoredAt || last.restoredAt === seen)
    return null
  const at = Date.parse(last.restoredAt)
  if (!Number.isNaN(at) && now - at > RESTORE_NOTICE_MAX_AGE_MS)
    return null
  const from = last.from || '另一台机器'
  if (last.ok)
    return { ok: true, text: `已从 ${from} 的备份恢复` }
  // a failed restore never leaves half the data: the server keeps (or rolls back to) the old one
  return { ok: false, text: `恢复失败，已回到原来的数据：${last.error || '原因未知'}` }
}
