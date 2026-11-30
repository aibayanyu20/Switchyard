import type { UpgradeMode, UpgradeState, UpgradeStatus, VersionInfo } from '@/api/types'

/** 检查版本 / 一键升级: pure helpers (version compare, texts, the progress state machine). */

interface Semver {
  major: number
  minor: number
  patch: number
  pre: string[]
}

const SEMVER = /^v?(\d+)\.(\d+)\.(\d+)(?:-([0-9A-Z.-]+))?$/i
/** what git describe appends after the tag ("3-gabc1234", "dirty") */
const DESCRIBE = /(?:^|-)\d+-g[0-9a-f]{4,40}(?:-dirty)?$|(?:^|-)dirty$/

function parse(v: string): Semver | null {
  const m = SEMVER.exec(v.trim())
  if (!m || (m[4] && DESCRIBE.test(m[4])))
    return null
  return { major: Number(m[1]), minor: Number(m[2]), patch: Number(m[3]), pre: m[4] ? m[4].split('.') : [] }
}

/** a release version such as v0.12.0 or v1.0.0-rc.1 (not "dev" or a git describe build) */
export function isReleaseVersion(v: string): boolean {
  return parse(v) !== null
}

/**
 * Semver order of two versions: <0, 0, >0, or null when either is not a release
 * version. Same rules as the server (internal/upgrade.Compare).
 */
export function compareVersions(a: string, b: string): number | null {
  const x = parse(a)
  const y = parse(b)
  if (!x || !y)
    return null
  const d = x.major - y.major || x.minor - y.minor || x.patch - y.patch
  if (d !== 0)
    return Math.sign(d)
  if (!x.pre.length || !y.pre.length)
    return Math.sign(y.pre.length - x.pre.length) // a release sorts after its pre-releases
  for (let i = 0; i < Math.min(x.pre.length, y.pre.length); i++) {
    const p = x.pre[i]!
    const q = y.pre[i]!
    const pn = /^\d+$/.test(p)
    const qn = /^\d+$/.test(q)
    if (pn && qn && Number(p) !== Number(q))
      return Math.sign(Number(p) - Number(q))
    if (pn !== qn)
      return pn ? -1 : 1
    if (!pn && p !== q)
      return p < q ? -1 : 1
  }
  return Math.sign(x.pre.length - y.pre.length)
}

/** what 「检查版本」 leads to */
export type CheckOutcome =
  | { kind: 'upgrade' } // newer + 一键升级 works: confirm dialog
  | { kind: 'command', command: string, hint: string } // newer, but run a command on the server
  | { kind: 'no-package' } // newer, but no package for this server yet
  | { kind: 'latest' }
  | { kind: 'dev' } // dev build: cannot tell

/** one line explaining the command for installs the panel cannot upgrade */
export function modeHint(mode: UpgradeMode): string {
  switch (mode) {
    case 'docker':
      return '这是 Docker 部署：在服务器上 docker-compose.yml 所在的目录运行下面的命令，拉取新镜像。'
    case 'systemd-legacy':
      return '先在服务器上运行一次这条命令，以后就能在面板里一键升级。'
    default:
      return '这台服务器不是用一键安装脚本装的：在服务器上运行下面的命令升级。'
  }
}

/** install mode → short label */
export function modeLabel(mode: UpgradeMode): string {
  switch (mode) {
    case 'panel':
      return '一键安装（systemd）'
    case 'docker':
      return 'Docker'
    case 'systemd-legacy':
      return '一键安装（还没有面板升级组件）'
    default:
      return '手动运行'
  }
}

export function checkOutcome(info: Pick<VersionInfo, 'newer' | 'comparable' | 'mode' | 'command' | 'assetOk'>): CheckOutcome {
  if (!info.comparable)
    return { kind: 'dev' }
  if (!info.newer)
    return { kind: 'latest' }
  if (info.mode !== 'panel')
    return { kind: 'command', command: info.command, hint: modeHint(info.mode) }
  if (!info.assetOk)
    return { kind: 'no-package' }
  return { kind: 'upgrade' }
}

/** status.json state → Chinese label */
export function upgradeStateText(state: UpgradeState): string {
  switch (state) {
    case 'running':
      return '正在升级'
    case 'done':
      return '升级完成'
    case 'failed':
      return '升级失败'
    case 'rolled_back':
      return '新版本没能启动，已自动回滚'
    default:
      return '没有升级记录'
  }
}

// ---------------------------------------------------------------------------
// progress (polling GET /api/system/upgrade every 2 s)
// ---------------------------------------------------------------------------

export type UpgradePhase =
  | 'waiting' // request written, the helper has not started yet
  | 'running' // downloading / installing
  | 'restarting' // the API stopped answering: Switchyard restarts
  | 'done' // the new version answers
  | 'relogin' // the server is back, but the restart ended the session
  | 'failed' // failed or rolled back (error + log)
  | 'timeout' // the API did not come back in time

export interface UpgradeProgress {
  phase: UpgradePhase
  /** the version being installed */
  target: string
  /** status.json "at" before the request: an older failure must not count */
  baselineAt: string
  /** ms timestamp when the API stopped answering (null = answering) */
  downSince: number | null
  /** ms timestamp of the first poll (null before it): overall deadlines */
  startedAt: number | null
  error: string
  log: string
}

/** how long the API may stay away during the restart */
export const RESTART_TIMEOUT_MS = 120_000
/** the helper picks a request up within seconds; this long means it is not running */
export const WAITING_TIMEOUT_MS = 180_000
/** the helper is killed after 15 min (TimeoutStartSec); the server calls 20 min stale */
export const RUNNING_TIMEOUT_MS = 20 * 60_000

export const HELPER_DOWN_TEXT = '服务器上的升级服务没有响应。请在服务器上重新运行一次升级命令：curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --upgrade ，之后就能在面板里一键升级。'

export type UpgradePoll =
  | { ok: true, status: UpgradeStatus }
  | { ok: false, unauthorized: boolean }

export function startProgress(target: string, baseline: Pick<UpgradeStatus, 'at'> | null | undefined): UpgradeProgress {
  return { phase: 'waiting', target, baselineAt: baseline?.at ?? '', downSince: null, startedAt: null, error: '', log: '' }
}

export function isFinalPhase(p: UpgradePhase): boolean {
  return p === 'done' || p === 'relogin' || p === 'failed' || p === 'timeout'
}

/** next progress state after one poll at `now` (ms) */
export function stepProgress(s: UpgradeProgress, r: UpgradePoll, now: number): UpgradeProgress {
  if (isFinalPhase(s.phase))
    return s
  if (s.startedAt === null)
    s = { ...s, startedAt: now }
  if (!r.ok) {
    // 401: a new process answers (sessions are in memory)
    if (r.unauthorized)
      return { ...s, phase: 'relogin', downSince: null }
    const downSince = s.downSince ?? now
    if (now - downSince > RESTART_TIMEOUT_MS)
      return { ...s, phase: 'timeout', downSince }
    return { ...s, phase: 'restarting', downSince }
  }
  const st = r.status
  const fresh = st.at !== '' && st.at !== s.baselineAt
  const base = { ...s, downSince: null, log: st.log }
  if (fresh && (st.state === 'failed' || st.state === 'rolled_back'))
    return { ...base, phase: 'failed', error: st.error || upgradeStateText(st.state) }
  if (st.current === s.target)
    return { ...base, phase: 'done' }
  if (fresh && st.state === 'done')
    return { ...base, phase: 'done', target: st.to || s.target }
  const elapsed = now - (s.startedAt ?? now)
  // nobody picks the request up: the upgrade service on the server is not running
  if (st.pending && (st.stuck || elapsed > WAITING_TIMEOUT_MS))
    return { ...base, phase: 'failed', error: HELPER_DOWN_TEXT }
  if (st.pending)
    return { ...base, phase: 'waiting' }
  if (elapsed > RUNNING_TIMEOUT_MS)
    return { ...base, phase: 'timeout' }
  if (fresh && st.state === 'running')
    return { ...base, phase: 'running' }
  if (s.phase === 'waiting' && elapsed > WAITING_TIMEOUT_MS)
    return { ...base, phase: 'failed', error: HELPER_DOWN_TEXT }
  return { ...base, phase: s.phase === 'restarting' ? 'running' : s.phase }
}

/** one line for the progress dialog */
export function phaseText(p: UpgradeProgress): string {
  switch (p.phase) {
    case 'waiting':
      return '正在准备升级…'
    case 'running':
      return `正在下载并安装 ${p.target}…`
    case 'restarting':
      return '正在重启…'
    case 'done':
      return `已升级到 ${p.target}`
    case 'relogin':
      return '服务已重启，请重新登录确认升级结果'
    case 'failed':
      return p.error || '升级失败'
    case 'timeout':
      return p.downSince !== null
        ? '等了 2 分钟服务还没有恢复：请到服务器上查看 systemctl status switchyard'
        : '升级太久没有完成：请到服务器上查看 journalctl -u switchyard-upgrade'
  }
}

/** sessionStorage key: the version to confirm after logging in again */
export const UPGRADE_TARGET_KEY = 'sy-upgrade-target'
