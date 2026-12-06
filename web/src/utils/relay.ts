// Pure helpers for 中转机 (relays, v0.7). No Vue, no API calls (unit-tested in tests/relay.test.ts).

import type {
  NatPort,
  Node,
  OutboundRef,
  Relay,
  RelayAuthType,
  RelayCredentials,
  RelayJob,
  RelayStatus,
  StepStatus,
  SuggestItem,
  SuggestProbe,
  SuggestRecommend,
} from '../api/types.ts'
import { natPortsTextProblem, parseNatPorts } from './natPorts.ts'

/** sing-box version deployed on relays (mirrors internal/relay/pins.go) */
export const RELAY_SINGBOX_VERSION = '1.14.6'

export function relayRef(id: number): OutboundRef {
  return `relay:${id}`
}

/** relay:N → N (same digit rules as node refs), else null */
export function refRelayId(ref: string | null | undefined): number | null {
  const m = /^relay:([1-9]\d*)$/.exec(ref ?? '')
  return m ? Number(m[1]) : null
}

export type TagColor = 'default' | 'processing' | 'success' | 'error' | 'warning'

export interface StatusMeta {
  label: string
  color: TagColor
}

const STATUS_META: Record<RelayStatus, StatusMeta> = {
  new: { label: '未部署', color: 'default' },
  deploying: { label: '部署中', color: 'processing' },
  ready: { label: '运行中', color: 'success' },
  failed: { label: '部署失败', color: 'error' },
  unreachable: { label: '连不上', color: 'warning' },
}

export function relayStatusMeta(status: RelayStatus | string): StatusMeta {
  return STATUS_META[status as RelayStatus] ?? { label: status || '未知', color: 'default' }
}

/** Card stripe + pill: ready → ok, unreachable → warn, failed → bad, deploying → warn, new / disabled → off */
export function relayCardState(r: Pick<Relay, 'status' | 'enabled'>): { status: 'ok' | 'warn' | 'bad' | 'off', pill: string } {
  const label = relayStatusMeta(r.status).label
  if (!r.enabled)
    return { status: 'off', pill: `已停用 · ${label}` }
  switch (r.status) {
    case 'ready':
      return { status: 'ok', pill: label }
    case 'unreachable':
    case 'deploying':
      return { status: 'warn', pill: label }
    case 'failed':
      return { status: 'bad', pill: label }
    default:
      return { status: 'off', pill: label }
  }
}

export interface StepIcon {
  /** clock | loading | check | warning | close | minus */
  icon: 'clock' | 'loading' | 'check' | 'warning' | 'close' | 'minus'
  color: TagColor
  label: string
}

const STEP_ICON: Record<StepStatus, StepIcon> = {
  pending: { icon: 'clock', color: 'default', label: '等待中' },
  running: { icon: 'loading', color: 'processing', label: '进行中' },
  done: { icon: 'check', color: 'success', label: '完成' },
  warn: { icon: 'warning', color: 'warning', label: '有提醒' },
  failed: { icon: 'close', color: 'error', label: '失败' },
  skipped: { icon: 'minus', color: 'default', label: '已跳过' },
}

export function stepStatusIcon(status: StepStatus | string): StepIcon {
  return STEP_ICON[status as StepStatus] ?? STEP_ICON.pending
}

const FINISHED_STEP: ReadonlySet<string> = new Set(['done', 'warn', 'skipped', 'failed'])

/** 0..100: finished steps count fully; a running step with byte progress adds its fraction. */
export function jobProgress(job: Pick<RelayJob, 'status' | 'steps'> | null | undefined): number {
  if (!job || !job.steps.length)
    return 0
  if (job.status === 'succeeded')
    return 100
  let n = 0
  for (const s of job.steps) {
    if (FINISHED_STEP.has(s.status))
      n += 1
    else if (s.status === 'running' && s.progress && s.progress.total > 0)
      n += Math.min(1, Math.max(0, s.progress.done / s.progress.total))
  }
  return Math.max(0, Math.min(100, Math.round((n / job.steps.length) * 100)))
}

const RECOMMEND_LABEL: Record<SuggestRecommend, string> = {
  relay: '需要中转',
  direct: '直连即可',
  either: '都能用',
  unreachable: '都不通',
}

export function recommendLabel(rec: SuggestRecommend | string): string {
  return RECOMMEND_LABEL[rec as SuggestRecommend] ?? rec
}

export function recommendColor(rec: SuggestRecommend | string): TagColor {
  return rec === 'relay' ? 'processing' : rec === 'direct' ? 'success' : rec === 'either' ? 'default' : 'error'
}

/** "182 ms" / "不通" */
export function suggestCellText(p: Pick<SuggestProbe, 'ok' | 'latencyMs'>): string {
  return p.ok && p.latencyMs >= 0 ? `${p.latencyMs} ms` : '不通'
}

/**
 * 「经中转更快 {ms} ms」 chip after 自动检测 ('' when the relay is not the winner): the time saved
 * when both paths work, else the latency through the relay (direct did not connect).
 */
export function relayGainText(it: Pick<SuggestItem, 'direct' | 'viaRelay'>): string {
  const d = it.direct
  const v = it.viaRelay
  if (!v.ok || v.latencyMs < 0)
    return ''
  if (!d.ok || d.latencyMs < 0)
    return `经中转更快 ${v.latencyMs} ms`
  const gain = d.latencyMs - v.latencyMs
  return gain > 0 ? `经中转更快 ${gain} ms` : ''
}

/**
 * Preselection after 自动检测: nodes that need the relay; nodes already on this relay
 * stay selected unless 直连即可; 都不通 is never selected.
 */
export function defaultSuggestSelection(items: readonly Pick<SuggestItem, 'nodeId' | 'recommend' | 'currentRelayId'>[], relayId: number): number[] {
  const out: number[] = []
  for (const it of items) {
    if (it.recommend === 'unreachable')
      continue
    if (it.recommend === 'relay' || (it.currentRelayId === relayId && it.recommend !== 'direct'))
      out.push(it.nodeId)
  }
  return out
}

/**
 * Applies a suggest result on top of the current selection (never replaces it):
 * - nodes without a suggest item (disabled / not tested) keep their current state;
 * - 需要中转 → selected; 直连即可 → deselected;
 * - 都能用 / 都不通 → unchanged (an existing member is never dropped automatically,
 *   and a 都不通 node is never added).
 */
export function mergeSuggestSelection(
  current: readonly number[],
  items: readonly Pick<SuggestItem, 'nodeId' | 'recommend'>[],
): number[] {
  const sel = new Set(current)
  for (const it of items) {
    if (it.recommend === 'relay')
      sel.add(it.nodeId)
    else if (it.recommend === 'direct')
      sel.delete(it.nodeId)
  }
  return [...sel]
}

/**
 * What 完成 must change: set = newly selected, clear = previously on this relay and now deselected.
 * Nodes of 我的服务器 (serverId) are left alone: their server sets their relay (the API refuses them).
 */
export function relaySelectionChanges(
  nodes: readonly (Pick<Node, 'id' | 'relayId'> & Partial<Pick<Node, 'serverId'>>)[],
  relayId: number,
  selected: readonly number[],
): { set: number[], clear: number[] } {
  const sel = new Set(selected)
  const set: number[] = []
  const clear: number[] = []
  for (const n of nodes) {
    if (n.serverId)
      continue
    const on = n.relayId === relayId
    if (sel.has(n.id) && !on)
      set.push(n.id)
    else if (!sel.has(n.id) && on)
      clear.push(n.id)
  }
  return { set, clear }
}

export function nodesViaRelay<T extends Pick<Node, 'relayId'>>(nodes: readonly T[], id: number): T[] {
  return nodes.filter(n => n.relayId === id)
}

/** Node filter on the nodes page: 全部 / 经由中转 / 直连 / one relay. */
export type RelayFilter = 'all' | 'via' | 'direct' | number

export function matchRelayFilter(n: Pick<Node, 'relayId'>, f: RelayFilter | undefined): boolean {
  if (f === undefined || f === 'all')
    return true
  if (f === 'via')
    return n.relayId !== null && n.relayId !== undefined
  if (f === 'direct')
    return n.relayId === null || n.relayId === undefined
  return n.relayId === f
}

// ---- input validation (same rules as the server) ----

const IPV4 = /^(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)(?:\.(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)){3}$/
const LABEL = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i

function isIPv6(raw: string): boolean {
  if (!raw.includes(':') || !/^[0-9a-f:.]+$/i.test(raw))
    return false
  let s = raw
  const last = s.lastIndexOf(':')
  const tail = s.slice(last + 1)
  if (tail.includes('.')) {
    if (!IPV4.test(tail))
      return false
    s = `${s.slice(0, last + 1)}0:0`
  }
  const halves = s.split('::')
  if (halves.length > 2)
    return false
  const groups = halves.flatMap(h => (h ? h.split(':') : []))
  if (groups.some(g => !/^[0-9a-f]{1,4}$/i.test(g)))
    return false
  return halves.length === 2 ? groups.length < 8 : groups.length === 8
}

export function isHostOrIp(s: string): boolean {
  if (!s || s.length > 253)
    return false
  if (IPV4.test(s) || isIPv6(s))
    return true
  if (/^[\d.]+$/.test(s))
    return false
  return s.split('.').every(l => LABEL.test(l))
}

/** '' when ok, else a Chinese message. */
export function validateSshHost(raw: string, label = 'SSH 地址'): string {
  const s = raw.trim()
  if (!s)
    return label === 'SSH 地址' ? '请填写服务器地址' : `请填写${label}`
  if (s.includes('://') || /[/@\s[\]]/.test(s) || !isHostOrIp(s))
    return `${label}无效：只填 IP 或域名，不要带端口和 http://`
  return ''
}

/** 入口地址: optional, same rule as the host */
export function validateServerAddress(raw: string): string {
  return raw.trim() ? (validateSshHost(raw, '入口地址') ? '入口地址无效' : '') : ''
}

export function validateSshUser(raw: string): string {
  return /^[a-z_][a-z0-9_.-]{0,31}$/.test(raw.trim()) ? '' : 'SSH 用户名无效'
}

export function validateSshPort(p: number | null | undefined): string {
  return Number.isInteger(p) && (p as number) >= 1 && (p as number) <= 65535 ? '' : 'SSH 端口无效（1-65535）'
}

/** blank / 0 = random; else 1024–65535 and not 22 */
export function validateListenPort(p: number | null | undefined): string {
  if (p === null || p === undefined || p === 0)
    return ''
  return Number.isInteger(p) && p >= 1024 && p <= 65535 && p !== 22 ? '' : '中转端口必须在 1024-65535 之间'
}

// ---- display ----

export function formatFingerprint(fp: string | null | undefined): string {
  const s = (fp ?? '').trim()
  if (!s)
    return '—'
  return s.startsWith('SHA256:') ? s : `SHA256:${s}`
}

export function firewallLabel(f: string | null | undefined): string {
  switch (f) {
    case 'ufw':
      return 'ufw（将自动放行端口）'
    case 'firewalld':
      return 'firewalld（将自动放行端口）'
    case 'iptables-drop':
      return 'iptables 默认拒绝入站（需手动放行端口）'
    default:
      return '未检测到'
  }
}

export function privilegeLabel(p: string | null | undefined): string {
  switch (p) {
    case 'root':
      return 'root'
    case 'sudo-nopasswd':
      return 'sudo（免密码）'
    case 'sudo-password':
      return 'sudo（需要密码）'
    default:
      return p || '—'
  }
}

export function securityGroupNotice(port: number): string {
  return `请在云服务商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 ${port}`
}

/** "相差 45 秒" with a sign-independent number */
export function clockSkewText(sec: number): string {
  const a = Math.abs(Math.round(sec))
  return a <= 1 ? '基本一致' : `相差 ${a} 秒`
}

const SSH_VIA_TIP = '有些机器只有在国外才连得上，可以在登录信息的「连接方式」里选一台能连上它的服务器。'
/** no other server yet: 连接方式 is not shown */
const SSH_VIA_NONE_TIP = '有些机器只有在国外才连得上：先添加一台能连上它的服务器，再经由那台连接。'

/**
 * Extra Chinese help for an error code from probe / deploy (shown under the error).
 * via = the login went through another server (连接方式); canVia = there is one to choose.
 */
export function relayErrorHelp(code: string | null | undefined, via = false, canVia = true): string {
  const tip = canVia ? SSH_VIA_TIP : SSH_VIA_NONE_TIP
  switch (code) {
    case 'ssh_timeout':
      return `请检查服务器地址和 SSH 端口是否正确，以及云服务商的安全组是否放行了 SSH 端口。${via ? '' : tip}`
    case 'ssh_refused':
      return '请确认 SSH 端口填对了（默认 22），并且服务器上的 SSH 服务正在运行。'
    case 'ssh_dns':
      return via
        ? '请检查域名有没有拼错，或者在登录信息的「连接方式」里换一台服务器。'
        : `这里解析不了这个域名，请检查有没有拼错。${tip}`
    case 'ssh_via':
      return '问题出在中间那台服务器上：先处理好它再重试，或者在登录信息的「连接方式」里换一台。'
    case 'ssh_auth':
      return '请重新输入用户名和密码（或私钥）。'
    case 'key_encrypted':
      return '这个私钥设置了密码，请在「私钥密码」里填写。'
    case 'key_passphrase':
      return '私钥密码不对，请重新输入。'
    case 'sudo_password':
    case 'sudo_wrong':
      return '在「不是 root 账号？」里填写 sudo 密码（通常就是登录密码）。'
    case 'credentials_required':
      return '面板没有保存 SSH 凭据，需要重新输入一次。'
    default:
      return ''
  }
}

export function relayDisplayAddress(r: Pick<Relay, 'host' | 'serverAddress' | 'listenPort' | 'publicListenPort'>): string {
  const h = r.serverAddress || r.host
  const p = r.publicListenPort || r.listenPort
  return h.includes(':') ? `[${h}]:${p}` : `${h}:${p}`
}

// ---- wizard form ----

/** In-memory SSH form of the add-relay wizard / credential prompt. Never persisted. */
export interface SshForm {
  name: string
  host: string
  sshPort: number
  sshUser: string
  authType: RelayAuthType
  password: string
  privateKey: string
  passphrase: string
  sudoPassword: string
  saveCredentials: boolean
  serverAddress: string
  /** null = random */
  listenPort: number | null
  /** v0.21 NAT machine: only the ports in natText (30001-30010, 30001:443) work */
  nat: boolean
  natText: string
  /** v0.27 连接方式: log in through this server (0 = direct) */
  sshViaId: number
}

export function emptySshForm(): SshForm {
  return {
    name: '',
    host: '',
    sshPort: 22,
    sshUser: 'root',
    authType: 'password',
    password: '',
    privateKey: '',
    passphrase: '',
    sudoPassword: '',
    saveCredentials: false,
    serverAddress: '',
    listenPort: null,
    nat: false,
    natText: '',
    sshViaId: 0,
  }
}

/** The forwarded ports of the form ([] = a normal server). */
export function natPortsOf(f: Pick<SshForm, 'nat' | 'natText'>): NatPort[] {
  return f.nat ? parseNatPorts(f.natText).ports : []
}

/** Credentials for the chosen auth type (only non-empty fields). */
export function credentialsOf(f: Pick<SshForm, 'authType' | 'password' | 'privateKey' | 'passphrase' | 'sudoPassword'>): RelayCredentials {
  const c: RelayCredentials = {}
  if (f.authType === 'password') {
    if (f.password)
      c.password = f.password
  }
  else {
    if (f.privateKey.trim())
      c.privateKey = f.privateKey.trim()
    if (f.passphrase)
      c.passphrase = f.passphrase
  }
  if (f.sudoPassword)
    c.sudoPassword = f.sudoPassword
  return c
}

/** First problem of the SSH form ('' = ok to probe). */
export function sshFormProblem(f: SshForm): string {
  return validateSshHost(f.host)
    || validateSshPort(f.sshPort)
    || validateSshUser(f.sshUser)
    || (f.name.trim().length > 64 ? '名称最多 64 个字符' : '')
    || validateServerAddress(f.serverAddress)
    || (f.nat ? natPortsTextProblem(f.natText, f.sshPort) : validateListenPort(f.listenPort))
    || (f.authType === 'password' ? (f.password ? '' : '请填写 SSH 密码') : (f.privateKey.trim() ? '' : '请粘贴或选择私钥文件'))
    || (f.authType === 'key' && f.privateKey.length > 16 * 1024 ? '私钥文件过大（最多 16 KB）' : '')
}

/**
 * v0.30: after a server rename, the generated nodes whose names were given
 * by hand keep them; the notice names them (at most `max`).
 */
export function keptNodesNotice(names: readonly string[], max = 5): string {
  const shown = names.slice(0, max).join('、')
  return `这些节点的名字是单独改过的，没有跟着服务器改名：${shown}${names.length > max ? ` 等 ${names.length} 个` : ''}。要改请到「节点」页编辑它们`
}
