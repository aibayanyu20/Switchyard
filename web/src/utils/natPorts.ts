// NAT machines (v0.21): the provider gives a domain and a few forwarded ports. Pure helpers, no Vue
// (unit-tested in tests/natPorts.test.ts). Mirrors internal/relay/nat.go: every stored port is the
// LOCAL one (what the server listens on); clients dial the public one.

import type { InboundInput, NatPort, Relay } from '../api/types.ts'
import { l4Of, portProblems } from './servers.ts'

export const MAX_NAT_PORTS = 1000
/** the relay service runs without the right to open ports below this */
export const MIN_RELAY_PORT = 1024

export const NAT_ACME_PROBLEM = '自动申请证书需要外网 443 端口转发到内网 443，这台 NAT 机器没有。请换成不需要证书的协议（推荐 VLESS Reality）'
export const NAT_ACME_PORT_PROBLEM = '自动申请证书只能用 443 端口，请把端口改成 443'

export function isNat(r: Pick<Relay, 'natPorts'> | null | undefined): boolean {
  return !!r?.natPorts?.length
}

/** The typed list cut into 「外网」 / 「外网:内网」 items; nothing is checked yet. */
function natItems(text: string): string[] {
  return text
    .replace(/[：]/g, ':')
    .replace(/\s*(?:-+>|[—–]>|→|=>)\s*/g, ':')
    .replace(/[—–~～]/g, '-')
    .replace(/\s*([:-])\s*/g, '$1')
    .split(/[\s,，、;；]+/)
    .filter(Boolean)
}

/**
 * 「30001-30010」 (外网 = 内网), 「30001:443」 (外网:内网), 「30001-30010:40001-40010」; separated by
 * spaces, commas or new lines. The first problem is reported in plain Chinese.
 */
export function parseNatPorts(text: string): { ports: NatPort[], problem: string } {
  const ports: NatPort[] = []
  const pub = new Set<number>()
  const loc = new Set<number>()
  const items = natItems(text)
  const fail = (problem: string) => ({ ports: [], problem })
  for (const it of items) {
    if (/^:\d/.test(it))
      return fail(`内网端口 ${it.slice(1, 12)} 还没有填对应的外网端口`)
    const m = /^(\d{1,5})(?:-(\d{1,5}))?(?::(\d{1,5})(?:-(\d{1,5}))?)?$/.exec(it)
    if (!m)
      return fail(`看不懂「${it.slice(0, 40)}」，每格只填一个端口（30001）或一段连续的端口（30001-30010）`)
    const p1 = Number(m[1])
    const p2 = m[2] ? Number(m[2]) : p1
    const l1 = m[3] ? Number(m[3]) : p1
    const l2 = m[4] ? Number(m[4]) : m[3] ? l1 : p2
    if ([p1, p2, l1, l2].some(p => p < 1 || p > 65535))
      return fail(`「${it}」里的端口要在 1-65535 之间`)
    if (p2 < p1 || l2 < l1)
      return fail(`「${it}」要把小的端口写在前面`)
    if (p2 - p1 !== l2 - l1)
      return fail(`「${it}」两边的端口数量不一样`)
    if (ports.length + p2 - p1 + 1 > MAX_NAT_PORTS)
      return fail(`可用端口最多 ${MAX_NAT_PORTS} 个`)
    for (let i = 0; i <= p2 - p1; i++) {
      if (pub.has(p1 + i))
        return fail(`外网端口 ${p1 + i} 重复了`)
      if (loc.has(l1 + i))
        return fail(`内网端口 ${l1 + i} 重复了`)
      pub.add(p1 + i)
      loc.add(l1 + i)
      ports.push({ public: p1 + i, local: l1 + i })
    }
  }
  return { ports, problem: '' }
}

/** The list as text again, consecutive ports folded (parseNatPorts reads it back). */
export function formatNatPorts(list: readonly NatPort[] | null | undefined): string {
  const out: string[] = []
  const l = list ?? []
  for (let i = 0; i < l.length;) {
    let n = 1
    while (i + n < l.length && l[i + n]!.public === l[i]!.public + n && l[i + n]!.local === l[i]!.local + n)
      n++
    const range = (a: number) => (n > 1 ? `${a}-${a + n - 1}` : `${a}`)
    out.push(l[i]!.public === l[i]!.local ? range(l[i]!.public) : `${range(l[i]!.public)}:${range(l[i]!.local)}`)
    i += n
  }
  return out.join(', ')
}

/** One group of the form: 外网端口 → 内网端口, each a port or a range (local '' = the same as public). */
export interface NatRow {
  public: string
  local: string
}

/** The groups of a list; what cannot be read is kept as typed, so the problem can be corrected. */
export function natRows(text: string): NatRow[] {
  const { ports, problem } = parseNatPorts(text)
  return (problem ? natItems(text) : formatNatPorts(ports).split(', ').filter(Boolean)).map((it) => {
    const i = it.indexOf(':')
    return i < 0 ? { public: it, local: problem ? '' : it } : { public: it.slice(0, i), local: it.slice(i + 1) }
  })
}

/** The groups as text (parseNatPorts reads it); empty groups are left out. */
export function natRowsText(rows: readonly NatRow[]): string {
  // a list typed into one side of a pair must not be read as other groups
  const one = (v: string) => v.replace(/[\s,，、;；:：]+/g, '/')
  return rows
    .map(r => ({ public: r.public.trim(), local: r.local.trim() }))
    .filter(r => r.public || r.local)
    .map(r => (!r.local || r.local === r.public ? r.public : `${one(r.public)}:${one(r.local)}`))
    .join(', ')
}

/**
 * The groups in a pasted text (null = an ordinary paste into the field): 「30001:443, 30002」, and the
 * table of a provider (外网 TAB 内网 per line, maybe with TCP / UDP).
 */
export function pastedNatRows(text: string): NatRow[] | null {
  const lines = text.replace(/[—–~～](?!>)/g, '-').split(/[\r\n]+/).filter(l => l.trim()).map((l) => {
    const bare = l.replace(/[\s/+]*\b(?:tcp|udp)\b[\s/+]*/gi, '\t').trim()
    const m = /^(\d+(?:-\d+)?)([ \t]+)(\d+(?:-\d+)?)$/.exec(bare)
    return m && (m[2]!.includes('\t') || bare !== l.trim()) ? `${m[1]}:${m[3]}` : bare
  })
  const list = lines.join('\n')
  if (!list || /^\d+(?:\s*-\s*\d+)?$/.test(list))
    return null
  // one line nobody can read stays in the field as it is; an input would glue several lines together
  return lines.length > 1 || !parseNatPorts(list).problem ? natRows(list) : null
}

/** 内外网对调: for a list typed the wrong way round. */
export function swapNatRows(rows: readonly NatRow[]): NatRow[] {
  return rows.map(r => (r.local.trim() ? { public: r.local, local: r.public } : { ...r }))
}

/** Problem of the typed list for a machine ('' = ok): also catches a list with only the SSH port. */
export function natPortsTextProblem(text: string, sshPort: number): string {
  const { ports, problem } = parseNatPorts(text)
  if (problem)
    return problem
  if (!ports.length)
    return '请填写服务商给你的可用端口'
  return ports.some(p => natUsable(p, sshPort)) ? '' : '只有 SSH 端口了，请再填至少一个端口'
}

/** A forward that can carry a service (not the SSH one). */
export function natUsable(p: NatPort, sshPort: number): boolean {
  return p.public !== sshPort && p.local !== 22
}

/** The port clients dial for a local port. */
export function natPublic(list: readonly NatPort[] | null | undefined, local: number): number {
  return list?.find(p => p.local === local)?.public ?? local
}

/** 「30001」 or 「30001 → 内网 443」 */
export function natPortLabel(p: NatPort): string {
  return p.public === p.local ? `${p.public}` : `${p.public} → 内网 ${p.local}`
}

export interface NatCtx {
  ports: readonly NatPort[]
  sshPort: number
  roleRelay?: boolean
  /** local relay port (0 / null = not chosen) */
  relayPort?: number | null
}

/** the provider forwards 443 → 443 (needed to apply for a certificate) */
const acmePort = (ctx: NatCtx) => ctx.ports.some(p => p.public === 443 && p.local === 443 && natUsable(p, ctx.sshPort))
const needsAcme = (s: InboundInput) => s.tlsMode === 'acme' && s.security === 'tls'

/**
 * Gives every protocol (and the relay) without a usable port one from the list, like the server does:
 * an unused port first, else one whose other transport is taken (TCP and UDP can share a port).
 * 0 = none left. Ports already chosen are kept. Returns local ports.
 */
export function assignNatPorts(specs: readonly InboundInput[], ctx: NatCtx): { ports: number[], relayPort: number } {
  const usable = ctx.ports.filter(p => natUsable(p, ctx.sshPort))
  const has = (local: number) => usable.some(p => p.local === local)
  const tcp = new Set<number>()
  const udp = new Set<number>()
  const claim = (port: number, l4: { tcp: boolean, udp: boolean }) => {
    if (l4.tcp)
      tcp.add(port)
    if (l4.udp)
      udp.add(port)
  }
  const ports = specs.map(s => (s.port && has(s.port) ? s.port : 0))
  // a certificate protocol on another port moves to 443 while that is free
  const tcp443 = specs.some((s, i) => ports[i] === 443 && l4Of(s.protocol ?? '').tcp) || (!!ctx.roleRelay && ctx.relayPort === 443)
  if (acmePort(ctx) && !tcp443) {
    const i = specs.findIndex(needsAcme)
    if (i >= 0)
      ports[i] = 443
  }
  ports.forEach((p, i) => p && claim(p, l4Of(specs[i]!.protocol ?? '')))
  let relayPort = 0
  if (ctx.roleRelay) {
    relayPort = ctx.relayPort && has(ctx.relayPort) ? ctx.relayPort : 0
    relayPort ||= usable.find(p => p.local >= MIN_RELAY_PORT && !tcp.has(p.local) && !udp.has(p.local))?.local ?? 0
    if (relayPort)
      claim(relayPort, { tcp: true, udp: true })
  }
  specs.forEach((s, i) => {
    if (ports[i] || needsAcme(s))
      return
    const l4 = l4Of(s.protocol ?? '')
    const free = usable.find(p => !tcp.has(p.local) && !udp.has(p.local))
      ?? usable.find(p => !(l4.tcp && tcp.has(p.local)) && !(l4.udp && udp.has(p.local)))
    if (free) {
      ports[i] = free.local
      claim(free.local, l4)
    }
  })
  return { ports, relayPort }
}

/** Port problem per protocol ('' = ok) of a NAT machine. */
export function natPortProblems(specs: readonly InboundInput[], names: readonly (string | undefined)[], ctx: NatCtx): string[] {
  const base = portProblems(specs.map((s, i) => ({ port: s.port ?? 0, protocol: s.protocol ?? '', name: names[i] })), {
    relayPort: ctx.roleRelay ? ctx.relayPort : null,
  })
  return specs.map((s, i) => {
    if (needsAcme(s) && !acmePort(ctx))
      return NAT_ACME_PROBLEM
    if (needsAcme(s) && s.port !== 443)
      return NAT_ACME_PORT_PROBLEM
    if (!s.port)
      return '可用端口不够用了，请多填几个端口，或者少选几个协议'
    if (!ctx.ports.some(p => p.local === s.port && natUsable(p, ctx.sshPort)))
      return `内网端口 ${s.port} 不在可用端口里`
    return base[i]!
  })
}

/** Problem of the relay's own port ('' = ok). */
export function natRelayProblem(ctx: NatCtx): string {
  if (!ctx.roleRelay || (ctx.relayPort && ctx.ports.some(p => p.local === ctx.relayPort && natUsable(p, ctx.sshPort))))
    return ''
  return ctx.ports.some(p => p.local >= MIN_RELAY_PORT && natUsable(p, ctx.sshPort))
    ? '中转：可用端口不够用了，请多填几个端口'
    : '中转需要一个 1024 以上的内网端口，可用端口里没有'
}

export interface NatMapping extends NatPort {
  tcp: boolean
  udp: boolean
  /** what uses it */
  names: string[]
}

/** The forwards the provider must have, one row per port (relay first, then the protocols). */
export function natMappings(
  list: readonly NatPort[],
  opts: { roleRelay?: boolean, listenPort?: number | null, inbounds: readonly { port: number, protocol: string, name: string }[] },
): NatMapping[] {
  const rows = new Map<number, NatMapping>()
  const add = (port: number, l4: { tcp: boolean, udp: boolean }, name: string) => {
    if (!port)
      return
    const x = rows.get(port) ?? { public: natPublic(list, port), local: port, tcp: false, udp: false, names: [] }
    x.tcp ||= l4.tcp
    x.udp ||= l4.udp
    x.names.push(name)
    rows.set(port, x)
  }
  if (opts.roleRelay && opts.listenPort)
    add(opts.listenPort, { tcp: true, udp: true }, '中转')
  for (const s of opts.inbounds)
    add(s.port, l4Of(s.protocol), s.name)
  return [...rows.values()]
}

/** natMappings of a saved server record */
export function serverNatMappings(r: Relay): NatMapping[] {
  return natMappings(r.natPorts ?? [], {
    roleRelay: r.roleRelay !== false || !r.inbounds?.length,
    listenPort: r.listenPort,
    inbounds: (r.inbounds ?? []).map(i => ({ port: i.port, protocol: i.protocol, name: i.label })),
  })
}

/** 「要加 UDP 的外网端口：30002、30003」 ('' = none) */
export function natUdpText(rows: readonly NatMapping[]): string {
  const udp = rows.filter(r => r.udp).map(r => r.public)
  return udp.length ? `这些外网端口要加 UDP 映射：${udp.join('、')}` : ''
}

/** Reminder of a NAT machine (the counterpart of securityGroupAlert); `ports` = securityGroupPorts */
export function natOpenPortsAlert(ports: string): string {
  return `请到服务商后台的「端口映射 / NAT 转发」确认这些映射都已添加${ports ? `：${ports}` : ''}。${/外网 (\d+) → 内网 (?!\1\D)/.test(ports) ? '如果外网和内网正好反了，到服务器详情的「设置」里点「内外网对调」，保存后重新部署。' : ''}`
}
