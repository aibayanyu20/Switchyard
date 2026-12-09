// v0.18 服务器详情 page (/servers/:id, was a drawer with modals on top). Pure helpers, no Vue
// (unit-tested in tests/serverDetail.test.ts).

import type { InboundInput, JobKind, Relay, RelayJob, ServerInboundView, ServerTestResponse } from '../api/types.ts'
import { inboundsOkText, timeoutLike } from './servers.ts'

/** Sections of the page, in phone reading order (ids: `sec-<name>`; wide screens put deploy + overview in the side column) */
export const SERVER_SECTIONS = ['deploy', 'protocols', 'relay', 'overview', 'settings', 'info'] as const
export type ServerSection = typeof SERVER_SECTIONS[number]

/** Old drawer tabs / card actions that now open the page at a section */
export type ServerOpenAction = 'detail' | 'info' | 'share' | 'protocols' | 'nodes'

/** `?section=` of the page → a known section (anything else: none) */
export function sectionFromQuery(v: unknown): ServerSection | null {
  const s = Array.isArray(v) ? v[0] : v
  return typeof s === 'string' && (SERVER_SECTIONS as readonly string[]).includes(s) ? s as ServerSection : null
}

/**
 * Where a card action goes on the detail page: 套餐与流量 / 分享 → that section,
 * 修改协议 → the protocols section in edit mode, 选择经由它的节点 → the relay section with the picker open.
 */
export function serverDetailLocation(id: number, action: ServerOpenAction = 'detail') {
  const query: Record<string, string> = {}
  switch (action) {
    case 'info':
      query.section = 'info'
      break
    case 'share':
      query.section = 'protocols'
      break
    case 'protocols':
      query.section = 'protocols'
      query.edit = 'protocols'
      break
    case 'nodes':
      query.section = 'relay'
      query.pick = 'nodes'
      break
  }
  return { name: 'server' as const, params: { id: String(id) }, query }
}

type DeployFields = Pick<Relay, 'deployedAt' | 'pendingDeploy' | 'upgradeAvailable' | 'inbounds'>

/** The main deploy button: 继续部署 / 部署 (never deployed), 立即部署 (pending changes), 升级, 重新部署 */
export function serverDeployLabel(s: DeployFields): string {
  if (!s.deployedAt)
    return (s.inbounds?.length ?? 0) > 0 ? '继续部署' : '部署'
  if (s.pendingDeploy)
    return '立即部署'
  return s.upgradeAvailable ? '升级' : '重新部署'
}

/** Heading of the progress dialog (ServerJobModal) for a job started from the page or a card */
export function serverJobTitle(s: DeployFields, kind: 'deploy' | 'uninstall', adoptLegacy = false): string {
  if (kind === 'uninstall')
    return '卸载服务'
  if (adoptLegacy)
    return '接管旧安装'
  if (!s.deployedAt)
    return '部署'
  if (s.pendingDeploy)
    return '部署改动'
  return s.upgradeAvailable ? '升级' : '重新部署'
}

/** 部署 / 卸载 / 检测节点: the verb of a job kind */
export function jobVerb(kind: JobKind | undefined): string {
  return kind === 'uninstall' ? '卸载' : kind === 'suggest' ? '检测节点' : '部署'
}

export interface JobLine {
  /** running: spinner; ok / warn / bad: the result icon; muted: canceled */
  tone: 'running' | 'ok' | 'warn' | 'bad' | 'muted'
  text: string
  /** the button that opens the progress dialog */
  action: '查看进度' | '查看详情'
}

/**
 * v0.31 the one line a card shows for a job (the steps themselves live in the progress dialog):
 * 「正在部署：安装 sing-box…（3/7）」 while it runs, then 「部署成功」 / 「部署失败：原因」. The reason
 * is left out when `statusMessage` (the server's, shown below the line) already starts with it.
 */
export function jobLine(job: Pick<RelayJob, 'kind' | 'status' | 'steps' | 'error'> | null | undefined, statusMessage = ''): JobLine | null {
  if (!job)
    return null
  const verb = jobVerb(job.kind)
  const steps = job.steps ?? []
  if (job.status === 'running') {
    let i = steps.findIndex(s => s.status === 'running')
    if (i < 0)
      i = steps.findIndex(s => s.status === 'pending')
    const step = i >= 0 ? steps[i] : undefined
    return { tone: 'running', action: '查看进度', text: step ? `正在${verb}：${step.title}…（${i + 1}/${steps.length}）` : `正在${verb}…` }
  }
  if (job.status === 'succeeded') {
    const warns = steps.filter(s => s.status === 'warn').length
    return warns
      ? { tone: 'warn', action: '查看详情', text: `${verb}完成，有 ${warns} 个提醒` }
      : { tone: 'ok', action: '查看详情', text: `${verb}成功` }
  }
  if (job.status === 'canceled')
    return { tone: 'muted', action: '查看详情', text: `已取消${verb}` }
  const failed = steps.find(s => s.status === 'failed')
  const why = job.error || (failed ? `${failed.title}没有完成` : '')
  // the server's own status message (the card's message icon lists it) already says why
  if (!why || (!!job.error && statusMessage.startsWith(job.error)))
    return { tone: 'bad', action: '查看详情', text: `${verb}失败` }
  return { tone: 'bad', action: '查看详情', text: `${verb}失败：${why}` }
}

/**
 * r14 the same line for a narrow cell (the servers table, under the name): 「部署中 2/4」,
 * 「部署成功」, 「部署失败」, 「部署完成 · 2 个提醒」 — no step title or reason (the full line
 * is the title, the steps are in the progress dialog).
 */
export function jobLineShort(job: Pick<RelayJob, 'kind' | 'status' | 'steps' | 'error'> | null | undefined): string {
  if (!job)
    return ''
  const verb = jobVerb(job.kind)
  const steps = job.steps ?? []
  if (job.status === 'running') {
    let i = steps.findIndex(s => s.status === 'running')
    if (i < 0)
      i = steps.findIndex(s => s.status === 'pending')
    return i >= 0 ? `${verb}中 ${i + 1}/${steps.length}` : `${verb}中`
  }
  if (job.status === 'succeeded') {
    const warns = steps.filter(s => s.status === 'warn').length
    return warns ? `${verb}完成 · ${warns} 个提醒` : `${verb}成功`
  }
  if (job.status === 'canceled')
    return `已取消${verb}`
  return `${verb}失败`
}

/**
 * The job whose finish a card's line missed: the server's activeJobId went from `prev` to nothing
 * (another poller, the dialog's or the 15 s list reload, refreshed the server first) and the line
 * never saw `prev` finish (`seen` is the id of the last finished job it has). The line fetches
 * that job once so 「部署成功 / 部署失败」 still shows.
 */
export function missedFinish(prev: string | null | undefined, next: string | null | undefined, seen: string | null | undefined): string | null {
  return prev && !next && seen !== prev ? prev : null
}

/** The toast after 检测 of one server (exit protocols first, then the relay port). `inbounds` (the
 *  server's) names the failed protocols that use UDP only: the usual cause is a TCP-only security group. */
export function serverTestMessage(
  res: Pick<ServerTestResponse, 'tcp' | 'delay' | 'inbounds'>,
  inbounds: readonly Pick<ServerInboundView, 'key' | 'label' | 'port' | 'publicPort' | 'l4'>[] = [],
): { type: 'success' | 'warning' | 'error', text: string } {
  const items = res.inbounds ?? []
  if (items.length) {
    const t = inboundsOkText(items)
    if (items.every(i => i.delayMs >= 0))
      return { type: 'success', text: `服务器正常：${t}` }
    if (items.some(i => i.delayMs >= 0)) {
      const udp = inbounds.filter(ib => ib.l4.length === 1 && ib.l4[0] === 'udp' && items.some(i => i.key === ib.key && i.delayMs < 0 && timeoutLike(i.error)))
      const note = udp.length
        ? `。${udp.map(ib => ib.label).join('、')} 只走 UDP，请确认安全组/防火墙（或端口映射）放行了 ${udp.map(ib => `UDP ${ib.publicPort || ib.port}`).join('、')}`
        : ''
      return { type: 'warning', text: `部分可用：${t}${note}` }
    }
    return { type: 'error', text: `连不上：${items.find(i => i.error)?.error || res.tcp.error || '所有协议测速都失败了'}` }
  }
  if (!res.tcp.ok)
    return { type: 'error', text: `连不上中转机：${res.tcp.error || '连接失败'}` }
  if (res.delay.ok)
    return { type: 'success', text: `中转机正常：经中转 ${res.delay.latencyMs} ms` }
  return { type: 'warning', text: `端口可连接，但经中转测速失败：${res.delay.error}` }
}

/** The test counts as usable when the port answers or any protocol passed the delay test */
export function serverTestOk(res: Pick<ServerTestResponse, 'tcp' | 'inbounds'>): boolean {
  return res.tcp.ok || (res.inbounds ?? []).some(i => i.delayMs >= 0)
}

/** Snapshot of the protocols editor (for 「有修改还没保存」): kept specs + added ones + the two switches */
export function protocolsSnapshot(specs: readonly InboundInput[], firewallAuto: boolean, exitAllowPrivate: boolean): string {
  return JSON.stringify({ specs, firewallAuto, exitAllowPrivate })
}

/**
 * 修改协议 save body: firewallAuto / exitAllowPrivate are sent only when the editor's value differs from
 * the server's current one, so a change made meanwhile in the page's 设置 card is never reverted.
 */
export function protocolsUpdateBody(
  specs: readonly InboundInput[],
  firewallAuto: boolean,
  exitAllowPrivate: boolean,
  server: Pick<Relay, 'firewallAuto' | 'exitAllowPrivate'>,
): { inbounds: InboundInput[], firewallAuto?: boolean, exitAllowPrivate?: boolean } {
  return {
    inbounds: specs.map(x => ({ ...x })),
    ...(firewallAuto !== (server.firewallAuto ?? true) ? { firewallAuto } : {}),
    ...(exitAllowPrivate !== (server.exitAllowPrivate ?? false) ? { exitAllowPrivate } : {}),
  }
}

/**
 * The server's firewallAuto / exitAllowPrivate changed outside the editor (设置 card): an editor value the
 * user has not touched (still equal to the old server value) follows the new one; a touched one is kept.
 */
export function followOutside(local: boolean, oldServer: boolean, newServer: boolean): boolean {
  return local === oldServer ? newServer : local
}
