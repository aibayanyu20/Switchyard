// v0.31 我的服务器: every error / warning / hint of one server as a list, so the card keeps a
// fixed layout and shows them behind one flashing icon next to the name (ServerAlerts.vue; the
// table's name cell uses the same icon). Pure: no Vue, no API calls (tests/serverAlerts.test.ts).

import type { Relay, ServerLiveStatus, ServerPing, UsageServerRow } from '../api/types.ts'
import type { ProbeState } from './serverStatus.ts'
import { expiryBox, highLoad, pingAllLost, pingPortLabel, pingSkipped, pingViaName, pingWhen, quotaMeter, quotaNearlyFull } from './probeDashboard.ts'
import { serverDeployLabel } from './serverDetail.ts'
import { reportTip } from './serverStatus.ts'

export type AlertLevel = 'error' | 'warning' | 'info'

/** what the link under a message does: the card's (and the table row's) existing actions */
export type AlertActionKind = 'deploy' | 'edit' | 'info' | 'test'

export interface ServerAlert {
  /** stable id of the kind of message (the acknowledgement uses it, not changing numbers) */
  key: string
  level: AlertLevel
  title: string
  text: string
  action?: { kind: AlertActionKind, label: string }
  /** the part of the text that makes it a new message (an error text); '' = the key alone */
  sig?: string
}

export interface AlertInput {
  server: Pick<Relay, 'status' | 'statusMessage' | 'enabled' | 'deployedAt' | 'pendingDeploy' | 'activeJobId' | 'inbounds' | 'upgradeAvailable' | 'info'>
  probe: ProbeState
  /** v0.33 the live entry's 状态上报 (absent: no entry, or an older backend) */
  live?: Pick<ServerLiveStatus, 'report' | 'reportWhy'>
  /** the 本期流量 row (exit servers only on the card) */
  usage?: UsageServerRow
  /** 从家里到这台服务器 (absent: disabled, or an older backend) */
  ping?: ServerPing
  daysLeft: number | null
  /** ms: the clock for 「10:00 那一轮」 (default: now) */
  now?: number
}

const RANK: Record<AlertLevel, number> = { error: 0, warning: 1, info: 2 }

/** 「连接超时：…」 / 「SSH 握手失败」: a login problem, fixed in 编辑登录信息 */
const LOGIN_HINT = /SSH|登录|密码|密钥|指纹|握手/

const EDIT = { kind: 'edit', label: '编辑登录信息' } as const
const INFO = { kind: 'info', label: '购买与到期' } as const

/**
 * Every message of one server, most severe first (error > warning > info, then the order below).
 * error: 卸载失败 / 部署失败 / 连不上 / 已离线 / 从家里连不上 (经中转测的: 经 <中转> 连不上) / 采集失败 / 已过期;
 * warning: 有改动未部署 / 检测提醒 / 负载高 / 上报程序连不上订阅地址 (v0.33) / 中转机不许转发 (AllowTcpForwarding) / 流量快用完 / 即将到期 (≤ 7 天, 没开自动续费);
 * info: 未部署, 没有实时状态 (停用 / 没存 SSH 凭据 / 没信任指纹), 可以改成服务器主动上报 (v0.33, 重新部署) / 先填好订阅地址 (v0.33), 没法从家里测 / 没法经中转测, 经中转这一轮没测成, 其他状态说明.
 * While a job runs the deploy messages wait (the job line says what happens). Each action shows
 * once: on the most severe message that has it.
 */
export function cardAlerts(i: AlertInput): ServerAlert[] {
  const s = i.server
  const out: ServerAlert[] = []
  const busy = !!s.activeJobId
  const deployed = !!s.deployedAt
  const label = serverDeployLabel(s)
  const msg = (s.statusMessage ?? '').trim()

  // ---- deploy state (the server record) ----
  if (!busy) {
    // an uninstall that failed keeps the status it had (failed / unreachable…): its message first
    if (msg.startsWith('卸载失败')) {
      out.push({ key: 'uninstall', level: 'error', title: '卸载失败', text: msg.replace(/^卸载失败[：:]\s*/, '') || msg, sig: msg })
    }
    else if (s.status === 'failed') {
      out.push({ key: 'failed', level: 'error', title: '部署失败', text: msg || '上次部署没有完成', sig: msg, action: { kind: 'deploy', label } })
    }
    else if (s.status === 'unreachable') {
      out.push({ key: 'unreachable', level: 'error', title: '连不上', text: msg || '检测时连不上这台服务器', sig: msg, action: LOGIN_HINT.test(msg) ? EDIT : { kind: 'test', label: '再检测一次' } })
    }
    else if (msg) {
      // ready: 「1/2 个协议可用」, a certificate warning…; new: 「已从服务器卸载」
      const plain = s.status === 'new'
      out.push({ key: 'message', level: plain ? 'info' : 'warning', title: plain ? '状态' : '检测提醒', text: msg, sig: msg })
    }
    // 部署失败 already says it is not deployed (and carries the deploy link)
    if (!deployed && s.status !== 'failed')
      out.push({ key: 'undeployed', level: 'info', title: '未部署', text: `点「${label}」把服务装到服务器上`, action: { kind: 'deploy', label } })
    else if (deployed && s.pendingDeploy)
      out.push({ key: 'pending', level: 'warning', title: '有改动未部署', text: '改过的设置还没装到服务器上，部署后才生效', action: { kind: 'deploy', label } })
  }

  // ---- 实时状态 ----
  const p = i.probe
  if (p.kind === 'none') {
    const disabled = !s.enabled
    out.push({ key: 'nolive', level: 'info', title: disabled ? '已停用' : '没有实时状态', text: p.text, sig: p.text, ...(disabled ? {} : { action: EDIT }) })
  }
  else if (p.kind === 'waiting' && p.error) {
    // the dot and the chip say 离线: the same word here
    out.push({ key: 'nolive-error', level: 'error', title: '已离线', text: `${p.error}（还没有拿到过数据）`, sig: p.error })
  }
  else if (p.kind === 'data' && !p.online && !p.connecting) {
    out.push({ key: 'offline', level: 'error', title: '已离线', text: p.error ? `${p.error}（显示的是最后一次数据）` : '显示的是最后一次数据', sig: p.error })
  }
  if (highLoad(p) && p.kind === 'data') {
    const parts = [
      p.cpu.pct >= 80 ? `CPU ${p.cpu.text}` : '',
      p.mem.pct >= 90 ? `内存 ${p.mem.text}` : '',
      p.disk.pct >= 90 ? `硬盘 ${p.disk.text}` : '',
    ].filter(Boolean)
    out.push({ key: 'load', level: 'warning', title: '负载高', text: parts.join(' · ') })
  }
  // v0.33 状态上报: not on yet (a redeploy turns it on), or it cannot get through; while a job
  // runs the deploy is what changes it
  const rt = busy ? null : reportTip(i.live?.report, s, i.live?.reportWhy)
  if (rt)
    out.push({ key: rt.key, level: rt.level, title: rt.title, text: rt.text, ...(rt.key === 'report-none' ? { action: { kind: 'deploy' as const, label } } : {}) })

  // ---- 从家里到这台服务器 ----
  const pg = i.ping
  if (pg) {
    const last = pg.rounds.at(-1)
    if (pg.kind === 'none') {
      // an exit with a 主中转 is never measured from home: say it is the relay path that cannot be measured
      out.push({ key: 'ping-none', level: 'info', title: pg.viaRelayId ? '没法经中转测延迟' : '没法从家里测延迟', text: pg.error || '没有可以从家里直接测的端口', sig: pg.error ?? '' })
    }
    else if (pingSkipped(last)) {
      // kind via: no connection to the relay this round, or its sshd does not allow forwarding (a setting to fix)
      const why = last?.error || pg.error || '这一轮没测'
      const fix = /AllowTcpForwarding/.test(why)
      out.push({ key: 'ping-skip', level: fix ? 'warning' : 'info', title: `经 ${pingViaName(pg)} 没测成`, text: why, sig: why })
    }
    else if (pingAllLost(last)) {
      const port = pingPortLabel(pg)
      const why = pg.error || last?.error || ''
      const title = pg.kind === 'via' ? `经 ${pingViaName(pg)} 连不上` : '从家里连不上'
      // a round runs every 30 / 60 min: say which one it was (not 「now」) and how to check now.
      // The reason and the time change from round to round: not a new message, the key alone
      const when = last ? pingWhen(last.at, i.now ?? Date.now()) : ''
      const which = when ? `${when} 那一轮` : '最近一轮'
      out.push({ key: 'ping-lost', level: 'error', title, text: `${which}${port ? `测 ${port} ` : ''}都没有应答${why ? `：${why}` : ''}。点「立即测」看看现在怎么样` })
    }
  }

  // ---- 本期流量 ----
  const q = quotaMeter(i.usage)
  if (q?.error) {
    const e = (i.usage?.lastError ?? '').trim()
    out.push({ key: 'quota-error', level: 'error', title: '流量采集失败', text: `本期流量最后一次没有采集成功${e ? `：${e}` : ''}，显示的是之前的数字`, sig: e })
  }
  if (q && quotaNearlyFull(i.usage)) {
    const over = q.text === '超出'
    out.push({ key: over ? 'quota-over' : 'quota-near', level: 'warning', title: over ? '本期流量已超出' : '本期流量快用完', text: `已用 ${q.caption}` })
  }

  // ---- 到期 ----
  const box = expiryBox(i.daysLeft, !!s.info?.autoRenew)
  const until = s.info?.expiresAt ? `（${s.info.expiresAt}）` : ''
  if (box.tone === 'bad')
    out.push({ key: 'expired', level: 'error', title: box.long, text: `到期日${until}已到，续费后在「购买与到期」里改一下到期日`, action: INFO })
  else if (box.tone === 'warn')
    out.push({ key: 'expiring', level: 'warning', title: '即将到期', text: `${box.long}${until}，没开自动续费`, action: INFO })

  const sorted = out.map((a, n) => ({ a, n })).sort((x, y) => RANK[x.a.level] - RANK[y.a.level] || x.n - y.n).map(x => x.a)
  // one link per action in the list: the first (most severe) message keeps it
  const seen = new Set<AlertActionKind>()
  return sorted.map((a) => {
    if (!a.action)
      return a
    if (seen.has(a.action.kind)) {
      const rest = { ...a }
      delete rest.action
      return rest
    }
    seen.add(a.action.kind)
    return a
  })
}

/** the most severe level, null = no message */
export function topLevel(alerts: readonly ServerAlert[]): AlertLevel | null {
  return alerts.reduce<AlertLevel | null>((top, a) => (top === null || RANK[a.level] < RANK[top] ? a.level : top), null)
}

/** the button's name: 「3 条提示：部署失败 等」 */
export function alertsLabel(alerts: readonly ServerAlert[]): string {
  if (!alerts.length)
    return ''
  return `${alerts.length} 条提示：${alerts[0]!.title}${alerts.length > 1 ? ' 等' : ''}`
}

/**
 * What makes a message a new one: its level, kind and error text, not the numbers that change
 * with every poll (CPU 93% → 94% is not a new message; a new error text is).
 */
export function alertSig(a: ServerAlert): string {
  return `${a.level}|${a.key}|${a.sig ?? ''}`
}

/**
 * The icon pulses while an error or warning is in the list that the user has not opened yet
 * (info never pulses). `seen` = the signatures of every message shown when the list was opened in
 * this tab: a message that went away does not make the others new again, a new or changed error
 * does.
 */
export function alertsPulse(alerts: readonly ServerAlert[], seen: readonly string[] | null | undefined): boolean {
  const known = new Set(seen ?? [])
  return alerts.some(a => (a.level === 'error' || a.level === 'warning') && !known.has(alertSig(a)))
}

/** the list was opened: remember its messages too (the newest last, at most ACK_MAX) */
export function mergeSeen(seen: readonly string[] | null | undefined, alerts: readonly ServerAlert[]): string[] {
  const out = (seen ?? []).filter(x => !alerts.some(a => alertSig(a) === x))
  out.push(...alerts.map(alertSig))
  return out.slice(-ACK_MAX)
}
const ACK_MAX = 40

/** sessionStorage key of one server's acknowledgement */
export function alertAckKey(id: number): string {
  return `sy-alert-ack:${id}`
}

/** the part of Storage the acknowledgements use (sessionStorage; tests pass their own) */
export type AckStorage = Pick<Storage, 'getItem' | 'setItem'>

/** the signatures stored for one server; storage off / full / broken JSON: none */
export function readSeen(store: AckStorage | undefined, id: number): string[] | null {
  try {
    const raw = store?.getItem(alertAckKey(id))
    if (!raw)
      return null
    const v: unknown = JSON.parse(raw)
    return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : null
  }
  catch {
    return null
  }
}

/** store them (a failing storage only means the pulse comes back after a reload) */
export function writeSeen(store: AckStorage | undefined, id: number, seen: readonly string[]): void {
  try {
    store?.setItem(alertAckKey(id), JSON.stringify(seen))
  }
  catch {}
}

/** a message's link is off while the same action is off on the card (a job runs, a check runs) */
export function alertActionDisabled(kind: AlertActionKind, s: { busy: boolean, testing: boolean }): boolean {
  switch (kind) {
    case 'deploy':
    case 'edit':
      return s.busy
    case 'test':
      return s.busy || s.testing
    case 'info':
      return false
  }
}
