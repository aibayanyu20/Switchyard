// Pure helpers for 我的服务器 (self-hosted exit servers, v0.9). No Vue, no API calls
// (unit-tested in tests/servers.test.ts). Mirrors internal/relay/catalog.go where noted.

import type {
  CatalogEntry,
  CatalogParam,
  InboundInput,
  InboundSpec,
  LegacyInstall,
  Relay,
  ServerInboundResult,
  ServerPortL4,
  ServerPortState,
  ServerProtocol,
  ShareLink,
} from '../api/types.ts'

/** What the wizard sets up: 直接当出口 / 中转 + 出口 / 只当中转机 */
export type ServerMode = 'exit' | 'chain' | 'relay'

export const DEFAULT_REALITY_TARGETS = ['www.microsoft.com', 'www.apple.com', 'gateway.icloud.com', 'www.amazon.com', 'addons.mozilla.org']

// ---- roles ----

/** The record carries the ss2022 relay inbound (mirrors model.Relay.HasRelayRole). */
export function hasRelayRole(r: Pick<Relay, 'roleRelay' | 'inbounds'>): boolean {
  return r.roleRelay !== false || !(r.inbounds?.length)
}

/** The record has exit protocols (generates nodes). */
export function isExitServer(r: Pick<Relay, 'inbounds'>): boolean {
  return (r.inbounds?.length ?? 0) > 0
}

/** Role chips of a server card: 「出口 · 2 个协议」, 「中转」 */
export function serverRoleChips(r: Pick<Relay, 'roleRelay' | 'inbounds'>): string[] {
  const out: string[] = []
  const n = r.inbounds?.length ?? 0
  if (n)
    out.push(`出口 · ${n} 个协议`)
  if (hasRelayRole(r))
    out.push('中转')
  return out
}

/** v0.31 the one role chip of a 我的服务器 card / table row: 「出口 · 2 个协议」, 「出口+中转 · 2 个协议」, 「中转」 */
export function serverRoleChip(r: Pick<Relay, 'roleRelay' | 'inbounds'>): string {
  const n = r.inbounds?.length ?? 0
  if (!n)
    return '中转'
  return `${hasRelayRole(r) ? '出口+中转' : '出口'} · ${n} 个协议`
}

// ---- L4 / ports (mirrors relay.L4Of / ServerPorts / fmtPorts) ----

export function l4Of(protocol: ServerProtocol | string): { tcp: boolean, udp: boolean } {
  switch (protocol) {
    case 'hysteria2':
    case 'hysteria':
    case 'tuic':
      return { tcp: false, udp: true }
    case 'shadowsocks':
    case 'naive':
    case 'socks':
    case 'mixed':
      return { tcp: true, udp: true }
    default:
      return { tcp: true, udp: false }
  }
}

/** "TCP" / "UDP" / "TCP+UDP" */
export function l4Text(protocol: ServerProtocol | string): string {
  const l = l4Of(protocol)
  return l.tcp && l.udp ? 'TCP+UDP' : l.udp ? 'UDP' : 'TCP'
}

/** Merged per-port firewall set: the relay port (tcp+udp) first, then each inbound (port 0 = not chosen yet, skipped). */
export function serverPortSet(opts: { roleRelay?: boolean, listenPort?: number | null, inbounds: readonly { port: number, protocol: string }[] }): ServerPortL4[] {
  const m = new Map<number, ServerPortL4>()
  const add = (p: ServerPortL4) => {
    if (!p.port || p.port <= 0)
      return
    const x = m.get(p.port)
    if (x) {
      x.tcp = x.tcp || p.tcp
      x.udp = x.udp || p.udp
      return
    }
    m.set(p.port, { ...p })
  }
  if (opts.roleRelay && opts.listenPort)
    add({ port: opts.listenPort, tcp: true, udp: true })
  for (const sp of opts.inbounds)
    add({ port: sp.port, ...l4Of(sp.protocol) })
  return [...m.values()]
}

/** "TCP 443、UDP 443、TCP/UDP 31234" (same text as the server's securityGroupPorts) */
export function formatPorts(set: readonly ServerPortL4[]): string {
  return set.map(p => (p.tcp && p.udp ? `TCP/UDP ${p.port}` : p.tcp ? `TCP ${p.port}` : `UDP ${p.port}`)).join('、')
}

/** The always-shown security-group reminder. */
export function securityGroupAlert(ports: string): string {
  const list = ports || '你选的协议端口'
  let s = `云服务器通常还有一道「安全组」，Switchyard 改不了。请到云厂商控制台放行：${list}。阿里云/腾讯云叫「安全组」，AWS 叫 Security Group，谷歌云叫「VPC 防火墙规则」，Vultr/DigitalOcean 叫 Firewall。`
  if (/UDP/.test(ports))
    s += 'UDP 要单独放行：只放行 TCP 的话，Hysteria2、TUIC 这类只走 UDP 的协议会一直超时。'
  if (/UDP 443(?!\d)/.test(ports))
    s += '谷歌云勾选的「允许 HTTPS 流量」只放行 TCP 443，UDP 443 要另加一条规则。'
  return s
}

/** A failed delay test that got no reply (no error text counts too): what a blocked port looks like */
export function timeoutLike(error: string | null | undefined): boolean {
  return !error || failureLabel(error) === '超时'
}

/**
 * The note under a protocol that uses UDP only (Hysteria2, TUIC…) whose delay test timed out while
 * another protocol works: a security group that opens only TCP drops UDP silently ('' otherwise).
 */
export function udpOnlyHint(l4: readonly string[], port: number | null | undefined, failed: boolean): string {
  if (!failed || l4.length !== 1 || l4[0] !== 'udp')
    return ''
  const p = port ? `UDP ${port}` : 'UDP 端口'
  return `只走 UDP，别的协议能连通不代表 UDP 也放行了：请确认安全组/防火墙（或端口映射）放行了 ${p}${port === 443 ? '。谷歌云的「允许 HTTPS 流量」只放行 TCP 443' : ''}`
}

/**
 * Port problems per inbound ('' = ok). port 0 = 自动 (never conflicts). Conflicts are per
 * (port, L4): TCP 443 + UDP 443 is fine; the relay port counts as TCP+UDP; the SSH port is reserved.
 */
export function portProblems(
  inbounds: readonly { port: number, protocol: string, name?: string }[],
  opts: { sshPort?: number, relayPort?: number | null } = {},
): string[] {
  return inbounds.map((sp, i) => {
    const p = sp.port
    if (!p)
      return ''
    if (!Number.isInteger(p) || p < 1 || p > 65535)
      return '端口必须在 1-65535 之间'
    if (opts.sshPort && p === opts.sshPort)
      return `${p} 是 SSH 端口，请换一个`
    const mine = l4Of(sp.protocol)
    if (opts.relayPort && p === opts.relayPort)
      return `${p} 已被中转功能使用（TCP+UDP）`
    for (let j = 0; j < inbounds.length; j++) {
      if (j === i || inbounds[j]!.port !== p)
        continue
      const other = l4Of(inbounds[j]!.protocol)
      if ((mine.tcp && other.tcp) || (mine.udp && other.udp)) {
        const both = mine.tcp && other.tcp ? 'TCP' : 'UDP'
        const name = inbounds[j]!.name?.trim()
        return `${both} ${p} 和${name ? ` ${name} ` : `第 ${j + 1} 个协议`}冲突`
      }
    }
    return ''
  })
}

/** `oursFree`: a port held by Switchyard's own service counts as free (redeploying the same
 *  server); false for a NEW server record, where it means another record's service is there. */
export interface PortStateOpts { oursFree?: boolean }

/**
 * Port state lines of a probe, e.g. 「443/TCP 可用」, 「443/UDP 已被其他程序占用」, and
 * 「443/TCP 已被 Switchyard 自己的服务使用」 for a new server (oursFree: false).
 */
export function portStateLines(states: readonly ServerPortState[] | undefined, opts: PortStateOpts = {}): { text: string, ok: boolean }[] {
  const out: { text: string, ok: boolean }[] = []
  const oursFree = opts.oursFree ?? true
  const line = (port: number, l4: string, busy: boolean, ours: boolean) => !busy || (ours && oursFree)
    ? { text: `${port}/${l4} 可用`, ok: true }
    : ours
      ? { text: `${port}/${l4} 已被 Switchyard 自己的服务使用（继续部署会替换它）`, ok: false }
      : { text: `${port}/${l4} 已被其他程序占用`, ok: false }
  for (const s of states ?? []) {
    if (s.tcp)
      out.push(line(s.port, 'TCP', !!s.busyTcp, !!s.ours))
    if (s.udp)
      out.push(line(s.port, 'UDP', !!s.busyUdp, !!s.ours))
  }
  return out
}

/** 「检查端口是否被占用」 summary: '443/TCP、443/UDP 都空闲' or the busy ones ('' = not checked) */
export function portCheckSummary(states: readonly ServerPortState[] | undefined, opts: PortStateOpts = {}): { text: string, ok: boolean } | null {
  const lines = portStateLines(states, opts)
  if (!lines.length)
    return null
  const bad = lines.filter(l => !l.ok)
  if (!bad.length) {
    const names = lines.map(l => l.text.replace(/ 可用$/, ''))
    return { text: `${names.join('、')} ${names.length > 1 ? '都' : ''}空闲`, ok: true }
  }
  return { text: bad.map(l => l.text).join('；'), ok: false }
}

/** busy-by-another-program message of one inbound port ('' = free / unknown) */
export function portBusyText(port: number, protocol: string, states: readonly ServerPortState[] | undefined, opts: PortStateOpts = {}): string {
  if (!port)
    return ''
  const s = states?.find(x => x.port === port)
  if (!s || (s.ours && (opts.oursFree ?? true)))
    return ''
  const l = l4Of(protocol)
  const busy: string[] = []
  if (l.tcp && s.busyTcp)
    busy.push('TCP')
  if (l.udp && s.busyUdp)
    busy.push('UDP')
  if (!busy.length)
    return ''
  return s.ours
    ? `服务器上 ${busy.join('/')} ${port} 已被 Switchyard 自己的服务使用，继续部署会替换它，请换一个端口`
    : `服务器上 ${busy.join('/')} ${port} 已被其他程序占用，请换一个端口`
}

// ---- catalog / specs ----

export function cloneSpec<T extends Partial<InboundSpec>>(s: T): T {
  return JSON.parse(JSON.stringify(s)) as T
}

/** New wizard entry from a catalog preset (port 0 = 自动). */
export function specFromEntry(e: Pick<CatalogEntry, 'id' | 'preset' | 'defaultPort'>): InboundInput {
  const s: InboundInput = { ...cloneSpec(e.preset), catalogId: e.id }
  delete s.key
  s.port = e.defaultPort || 0
  s.portAuto = !e.defaultPort
  return s
}

/** Catalog ids preselected in the wizard (推荐 + available). */
export function defaultSelection(entries: readonly Pick<CatalogEntry, 'id' | 'preselected' | 'available'>[]): string[] {
  return entries.filter(e => e.preselected && e.available).map(e => e.id)
}

/** The catalog entry an existing spec belongs to (drives its parameter list). */
export function catalogIdOf(sp: Pick<InboundSpec, 'protocol' | 'security' | 'method' | 'transport' | 'flow'> & Partial<Pick<InboundSpec, 'fallback'>>): string {
  switch (sp.protocol) {
    case 'trojan':
      // v0.10: a 伪装站 (set, even when switched off in the editor) = 「Trojan · 自己的域名」
      return sp.fallback !== undefined && sp.fallback !== null ? 'trojan-domain' : 'trojan'
    case 'vless':
      return sp.security === 'reality' && (sp.transport || 'tcp') === 'tcp' && sp.flow === 'xtls-rprx-vision' ? 'vless-reality' : 'vless'
    case 'shadowsocks':
      return sp.method === '2022-blake3-aes-128-gcm' || !sp.method ? 'ss2022' : 'shadowsocks'
    case 'http':
      return sp.security === 'tls' ? 'https' : 'http'
    default:
      return sp.protocol
  }
}

/** Short label (mirrors relay.InboundLabel), e.g. "VLESS Reality", "SS2022", "VMess ws TLS". */
export function inboundLabel(sp: Pick<InboundSpec, 'protocol' | 'security' | 'method' | 'transport'>): string {
  const NAMES: Record<string, string> = {
    vless: 'VLESS',
    vmess: 'VMess',
    trojan: 'Trojan',
    shadowsocks: 'Shadowsocks',
    hysteria2: 'Hysteria2',
    hysteria: 'Hysteria',
    tuic: 'TUIC',
    anytls: 'AnyTLS',
    shadowtls: 'ShadowTLS',
    naive: 'Naive',
    snell: 'Snell',
    socks: 'SOCKS5',
    http: 'HTTP',
    mixed: 'Mixed',
  }
  let l = NAMES[sp.protocol] ?? sp.protocol
  if (sp.protocol === 'shadowsocks' && (sp.method ?? '').startsWith('2022-'))
    return 'SS2022'
  if (sp.protocol === 'http' && sp.security === 'tls')
    return 'HTTPS'
  if (sp.security === 'reality')
    return `${l} Reality`
  if (sp.protocol === 'vless' || sp.protocol === 'vmess' || sp.protocol === 'trojan') {
    if (sp.transport && sp.transport !== 'tcp')
      l += ` ${sp.transport}`
    if (sp.security === 'tls' && sp.protocol !== 'trojan')
      l += ' TLS'
  }
  return l
}

/** PUT body entry from a stored inbound view (view-only fields dropped, key kept). */
export function toInboundInput(view: InboundSpec): InboundInput {
  const v = view as unknown as Record<string, unknown>
  const out: Record<string, unknown> = {}
  const KEYS: (keyof InboundSpec)[] = ['key', 'protocol', 'port', 'portAuto', 'security', 'tlsMode', 'domain', 'acmeEmail', 'transport', 'path', 'serviceName', 'flow', 'method', 'obfs', 'masquerade', 'congestion', 'upMbps', 'downMbps', 'version', 'realityTarget', 'handshakeSite', 'innerPort', 'fallback', 'name']
  for (const k of KEYS) {
    if (v[k] !== undefined && v[k] !== '' && v[k] !== null)
      out[k] = v[k]
  }
  return out as unknown as InboundInput
}

/** Whether a catalog parameter applies to the spec in its current shape. */
export function paramVisible(field: string, sp: Partial<InboundSpec>): boolean {
  const tls = sp.security === 'tls' || (!sp.security && ['trojan', 'hysteria2', 'hysteria', 'tuic', 'naive'].includes(sp.protocol ?? ''))
  switch (field) {
    case 'tlsMode':
      return tls && sp.protocol !== 'naive'
    case 'domain':
    case 'acmeEmail':
      return tls && sp.tlsMode === 'acme'
    case 'realityTarget':
      return sp.security === 'reality'
    case 'flow':
      return sp.protocol === 'vless' && (sp.transport || 'tcp') === 'tcp' && (sp.security === 'tls' || sp.security === 'reality')
    case 'path':
      return ['ws', 'httpupgrade', 'http'].includes(sp.transport ?? '')
    case 'serviceName':
      return sp.transport === 'grpc'
    case 'fallback':
      return sp.protocol === 'trojan' && (sp.transport || 'tcp') === 'tcp'
    default:
      return true
  }
}

const SITE_HOST = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/
const IPV4ISH = /^[\d.]+$/

/** Reality / ShadowTLS 伪装网站: a public hostname, not an IP (mirrors relay.ValidSiteHost). */
export function isSiteHost(h: string): boolean {
  const s = h.trim().toLowerCase()
  return s.length > 0 && s.length <= 253 && !IPV4ISH.test(s) && !s.includes(':') && SITE_HOST.test(s)
}

const URL_PATH = /^\/[\w.~/-]{0,63}$/
const SERVICE = /^[\w.-]{1,64}$/
const EMAIL = /^[\w.%+-]{1,64}@[a-z0-9.-]{1,190}\.[a-z]{2,24}$/i

/** Client-side checks of one spec (what the server also refuses), in plain Chinese. */
export function specProblems(sp: Partial<InboundSpec>): string[] {
  const p: string[] = []
  const transport = sp.transport || 'tcp'
  if (sp.flow === 'xtls-rprx-vision' && !(sp.protocol === 'vless' && transport === 'tcp' && (sp.security === 'tls' || sp.security === 'reality')))
    p.push('Vision 流控只能用在 VLESS + TCP 传输 + TLS/Reality 上')
  if (sp.protocol === 'vmess' && transport === 'grpc' && sp.security !== 'tls')
    p.push('VMess 使用 gRPC 时必须开启 TLS')
  if (sp.protocol === 'trojan' && !['tcp', 'ws', 'grpc'].includes(transport))
    p.push('Trojan 只支持 TCP / ws / gRPC 传输')
  if (sp.security === 'reality' && sp.protocol !== 'vless' && sp.protocol !== 'anytls')
    p.push('只有 VLESS 和 AnyTLS 支持 Reality')
  if (sp.security === 'reality' && !isSiteHost(sp.realityTarget ?? ''))
    p.push('伪装网站请填一个域名（例如 www.microsoft.com），不能是 IP')
  if (sp.protocol === 'shadowtls' && !isSiteHost(sp.handshakeSite ?? ''))
    p.push('伪装网站请填一个域名（例如 www.microsoft.com），不能是 IP')
  if (paramVisible('path', sp) && sp.path && !URL_PATH.test(sp.path))
    p.push('路径要以 / 开头，只能包含字母、数字和 . _ ~ / -（最多 64 个字符）')
  if (paramVisible('serviceName', sp) && sp.serviceName && !SERVICE.test(sp.serviceName))
    p.push('gRPC 服务名只能包含字母、数字和 . _ -（最多 64 个字符）')
  if (paramVisible('domain', sp)) {
    if (!isSiteHost(sp.domain ?? ''))
      p.push('请填写已解析到这台服务器的域名')
    if (!EMAIL.test(sp.acmeEmail ?? ''))
      p.push('请填写有效的邮箱（申请证书用）')
  }
  if (sp.fallback === 'nginx' && !paramVisible('fallback', sp))
    p.push('伪装站只能用在 Trojan + TCP 传输上')
  if (sp.masquerade && !/^https:\/\/\S+$/.test(sp.masquerade))
    p.push('伪装网址要以 https:// 开头')
  return p
}

// ---- parameter display ----

const OPTION_LABELS: Record<string, Record<string, string>> = {
  tlsMode: { self: '自动（自签名，推荐）', acme: '我有域名（自动申请证书）' },
  security: { reality: 'Reality（推荐）', tls: 'TLS', none: '不加密' },
  transport: { tcp: 'TCP（默认）', ws: 'WebSocket', grpc: 'gRPC', httpupgrade: 'HTTPUpgrade', http: 'HTTP/2' },
  flow: { '': '不使用', 'xtls-rprx-vision': 'Vision（推荐）' },
  obfs: { 'salamander': 'Salamander（推荐）', 'gecko': 'Gecko', '': '不混淆' },
  congestion: { bbr: 'BBR（推荐）', cubic: 'Cubic', new_reno: 'New Reno' },
  version: { 5: 'v5', 6: 'v6' },
  fallback: { 'nginx': '开启（nginx 伪装站）', '': '关闭' },
}

export function optionLabel(field: string, value: string): string {
  if (field === 'method')
    return value.startsWith('2022-') ? value : `${value}（兼容旧客户端）`
  if (field === 'security' && value === 'tls')
    return 'TLS'
  return OPTION_LABELS[field]?.[value] ?? (value || '不使用')
}

export function paramOptions(p: Pick<CatalogParam, 'field' | 'options'>): { label: string, value: string }[] {
  return (p.options ?? []).map(v => ({ label: optionLabel(p.field, v), value: v }))
}

// ---- results / errors ----

/** 「2/3 个协议可用」 ('' when nothing was tested) */
export function inboundsOkText(items: readonly Pick<ServerInboundResult, 'delayMs'>[] | undefined): string {
  if (!items?.length)
    return ''
  const ok = items.filter(i => i.delayMs >= 0).length
  return `${ok}/${items.length} 个协议可用`
}

/** Short label of a failed connection test: refused vs timeout read very differently
 *  (refused = nothing listens / firewall rejects; timeout = usually the security group). */
export function failureLabel(error: string | null | undefined): string {
  const e = (error ?? '').toLowerCase()
  if (!e)
    return '连接失败'
  if (/refused|拒绝/.test(e))
    return '连接被拒绝'
  if (/timeout|timed out|deadline|超时/.test(e))
    return '超时'
  if (/reset|eof/.test(e))
    return '连接被重置'
  return '连接失败'
}

/** A deploy result is usable when the relay port answers or any generated node passed the delay test. */
export function serverDeployUsable(r: { tcpOk: boolean, inbounds?: readonly Pick<ServerInboundResult, 'delayMs'>[] } | null | undefined): boolean {
  if (!r)
    return false
  if (r.inbounds?.length)
    return r.inbounds.some(i => i.delayMs >= 0) || r.tcpOk
  return r.tcpOk !== false
}

/** Plain-Chinese help for the /api/servers error codes. */
export function serverErrorHelp(code: string | null | undefined): string {
  switch (code) {
    case 'server_exists':
      return '这台服务器已经添加过了，请在「我的服务器」里打开它，修改协议或开启中转。'
    case 'inbound_in_use':
      return '要移除的协议生成的节点还在被设备或规则使用，请先把它们改成别的出口。'
    case 'relay_in_use':
      return '还有节点或服务器经过这台中转机，请先改掉它们再关闭中转功能。'
    case 'server_managed':
      return '这个节点由「我的服务器」自动生成，请到服务器里修改协议。'
    case 'unreachable_port':
      return '服务已经在服务器上运行，但从这里连不上。请到云厂商控制台的「安全组/防火墙」放行上面列出的端口，再点「重新检测」。'
    case 'chain_unreachable':
      return '中转机连不上这台出口服务器。请检查出口服务器的安全组是否允许中转机的 IP 访问这些端口。'
    case 'reality_target_unreachable':
      return '服务器访问不到这个伪装网站，Reality 会连不上，请换一个伪装网站。'
    case 'secrets_lost':
      return '服务器密钥丢失（可能换过数据目录或加密密钥）。点「重新生成密钥并部署」即可，已生成的节点会自动更新，但之前分享出去的链接会失效。'
    case 'not_relay':
      return '这台服务器没有开启中转功能。'
    case 'direct_twin_in_use':
      return '直连节点还在被使用，请先改成对应的原节点。'
    case 'via_twin_in_use':
      return '经这台中转的节点还在被设备、规则或规则方案使用，请先把它们改成对应的原节点，再去掉这条中转。'
    default:
      return ''
  }
}

export const SHARE_NO_LINK = '此协议没有通用分享链接，可复制 sing-box 配置'

/** Warnings to show above a share result (deduplicated). */
export function shareWarnings(links: readonly ShareLink[], top?: string): string[] {
  const out = new Set<string>()
  if (top)
    out.add(top)
  for (const l of links) {
    if (l.warning)
      out.add(l.warning)
  }
  if (!links.length && !out.size)
    out.add(SHARE_NO_LINK)
  return [...out]
}

/** Display address of an exit server ("203.0.113.7"; the relay port is added when it relays). */
export function serverDisplayAddress(r: Pick<Relay, 'host' | 'serverAddress' | 'listenPort' | 'publicListenPort' | 'roleRelay' | 'inbounds'>): string {
  const h = r.serverAddress || r.host
  if (isExitServer(r) && !hasRelayRole(r))
    return h
  if (!r.listenPort)
    return h
  const p = r.publicListenPort || r.listenPort
  return h.includes(':') ? `[${h}]:${p}` : `${h}:${p}`
}

// ---- v0.10 接管旧安装 ----

/** what detect_legacy.sh found, in plain Chinese */
export function legacyKindText(kind: string): string {
  switch (kind) {
    case 'A1':
    case 'A2':
      return '旧版 Trojan 一键脚本（trojan-gfw）'
    case 'A3':
      return 'Trojan 一键脚本（trojan-quickstart）'
    case 'A4':
      return 'Xray 一键脚本'
    case 'S':
      return '新版 Trojan 独立脚本'
    case 'M':
      return '已经由 Switchyard 管理'
    case 'none':
      return '没有找到旧的安装'
    default:
      return '有旧的安装，但识别不了'
  }
}

/** why a detected install cannot be taken over ('' when it can) */
export function legacyBlockedText(kind: string, adoptable: boolean): string {
  if (adoptable)
    return ''
  if (kind === 'M')
    return '这台服务器已经由 Switchyard 管理，不需要接管。'
  if (kind === 'none')
    return '服务器上没有旧的 Trojan 安装，直接部署就行。'
  return '这种安装方式还不支持自动接管。可以先手动卸载旧服务，再部署。'
}

/** an address Let's Encrypt accepts */
export function isEmail(s: string): boolean {
  return /^[\w.%+-]{1,64}@[a-z0-9.-]{1,190}\.[a-z]{2,24}$/i.test(s.trim())
}

/** where the download directory of the old script is served ('' = none) */
export function legacyDownloadUrl(l: Pick<LegacyInstall, 'domain' | 'downloadDir'> | null): string {
  const dir = l?.downloadDir?.split('/').filter(Boolean).pop()
  return l?.domain && dir ? `http://${l.domain}/${dir}/` : ''
}

// ---- v0.29 转发端口 ----

export interface SubForwardRow {
  /** fwd-<exit>-<key> (mirrors relay.FwdTag) */
  tag: string
  /** local port on the relay; 0 = no free port was left */
  port: number
  /** the port clients dial (the same one unless NAT) */
  publicPort: number
  /** 「东京 · VLESS Reality」 */
  label: string
}

/** The 转发端口 of relay r, for its detail page; server looks up the exit servers. */
export function subForwardRows(
  r: Pick<Relay, 'subFwd' | 'natPorts'>,
  server: (id: number) => Pick<Relay, 'name' | 'inbounds'> | undefined,
): SubForwardRow[] {
  return (r.subFwd ?? []).map((f) => {
    const exit = server(f.exit)
    const inbound = exit?.inbounds?.find(i => i.key === f.key)
    return {
      tag: `fwd-${f.exit}-${f.key}`,
      port: f.port,
      publicPort: f.port ? (r.natPorts?.find(p => p.local === f.port)?.public ?? f.port) : 0,
      label: `${exit?.name ?? `服务器 ${f.exit}`} · ${inbound?.label || f.key}`,
    }
  })
}

/**
 * 订阅中转 / 转发端口 that cannot be reached: Switchyard dials them again by itself
 * (internal/api/portrecheck.go, the alert text is relay.AutoRecheckNote), so opening them is enough.
 * Empty when a forward has no port: that row asks for a 重新部署, and the panel does not dial those.
 */
export function subPortsRecheckNote(r: Pick<Relay, 'natPorts'>, rows: Pick<SubForwardRow, 'port'>[]): string {
  if (!rows.length || rows.some(f => !f.port))
    return ''
  const nat = (r.natPorts?.length ?? 0) > 0
  return `上面这些端口连不上时，「流量与用量」页会提醒；${nat ? '加好映射后' : '放行后'}一分钟内会自动确认，提醒会自己消失，不用重新部署。`
}

/** the text under 「同时保留直连节点」 (保留直连节点: subscriptions v0.29, 节点 page v0.30) of an exit behind a relay */
export function keepDirectHint(s: Pick<Relay, 'keepDirect'>): string {
  if (s.keepDirect ?? true)
    return '除了经由中转的节点，「节点」页和订阅里都再给一个直接连这台服务器的节点，名字后面带「直连」。在不需要中转的地方可以手动选它；自动选择仍然只用经由中转的节点。改了立即生效，不用重新部署（订阅用户更新订阅即可）。'
  return '只有经由中转的节点。打开后，「节点」页和订阅里会再给一个直接连这台服务器的节点（名字后面带「直连」），在不需要中转的地方可以手动选它。'
}

// ---- v0.31 额外中转 (one exit through several relays) ----

/** mirrors the API limit on viaExtraIds */
export const MAX_VIA_EXTRAS = 8

/** the text under 「也经过这些中转」 on the server page */
export const VIA_EXTRA_HINT = '每加一台中转，「节点」页和订阅里就多一组名字后面带「· 经 它的名字」的节点，可以手动选。自动选择、整台服务器仍然只用主中转。经过 Switchyard 上网的设备立即生效；订阅要等那台中转自动重新部署一次（保存了 SSH 凭据会自动进行），然后更新订阅。出口服务器的安全组如果只放行了主中转的 IP，也要放行新中转的 IP。'

export function viaExtraHint(): string {
  return VIA_EXTRA_HINT
}

/** The chip of an exit behind relays: 「经由 台湾节点」 / 「经由 台湾节点，另有 丽萨美国」; '' = direct. */
export function viaRelaysLabel(s: Pick<Relay, 'viaRelayName'> & Partial<Pick<Relay, 'viaRelayId' | 'viaExtras'>>): string {
  const primary = s.viaRelayName || (s.viaRelayId ? `#${s.viaRelayId}` : '')
  if (!primary)
    return ''
  const extras = (s.viaExtras ?? []).map(x => x.name || `#${x.id}`)
  return extras.length ? `经由 ${primary}，另有 ${extras.join('、')}` : `经由 ${primary}`
}

type ViaExit = Pick<Relay, 'id'> & Partial<Pick<Relay, 'viaRelayId' | 'viaExtraIds'>>
type ViaCandidate = Pick<Relay, 'id' | 'roleRelay' | 'inbounds'>

/** Servers exit s can go through: the ones with the relay role, except s itself. */
export function viaCandidates<R extends ViaCandidate>(s: Pick<Relay, 'id'>, relays: readonly R[]): R[] {
  return relays.filter(r => r.id !== s.id && hasRelayRole(r))
}

/** Relays that can still become an 额外中转 of s (none without a primary, or at MAX_VIA_EXTRAS). */
export function extraRelayChoices<R extends ViaCandidate>(s: ViaExit, relays: readonly R[]): R[] {
  const extras = s.viaExtraIds ?? []
  if (!s.viaRelayId || extras.length >= MAX_VIA_EXTRAS)
    return []
  return viaCandidates(s, relays).filter(r => r.id !== s.viaRelayId && !extras.includes(r.id))
}

/**
 * Options of the primary 「经过哪台中转」 select. The current extras are listed too: choosing one
 * swaps it with the primary (the API keeps every node id on its route). 「不经过中转」 is disabled
 * while extras exist.
 */
export function primaryViaOptions<R extends ViaCandidate & Pick<Relay, 'name'>>(
  s: ViaExit,
  relays: readonly R[],
  pill: (r: R) => string,
): { value: number, label: string, disabled?: boolean, title?: string }[] {
  const extras = s.viaExtraIds ?? []
  const direct = extras.length
    ? { value: 0, label: '不经过中转（直接连接）', disabled: true, title: '先去掉下面的额外中转' }
    : { value: 0, label: '不经过中转（直接连接）' }
  return [direct, ...viaCandidates(s, relays).map(r => ({
    value: r.id,
    label: extras.includes(r.id) ? `${r.name}（额外中转，选它会和主中转互换）` : `${r.name}（${pill(r)}）`,
  }))]
}

/** PUT body that appends relay id to the extras of s. */
export function addExtraBody(s: ViaExit, id: number): { viaExtraIds: number[] } {
  const list = s.viaExtraIds ?? []
  return { viaExtraIds: list.includes(id) ? [...list] : [...list, id] }
}

/** PUT body that drops relay id from the extras of s. */
export function removeExtraBody(s: ViaExit, id: number): { viaExtraIds: number[] } {
  return { viaExtraIds: (s.viaExtraIds ?? []).filter(x => x !== id) }
}

/**
 * 新增节点 › 多加一条中转线路: the body that makes exit s go through relay id as well.
 * Without a primary yet the relay becomes the primary (「经过哪台中转」).
 */
export function relayRouteBody(s: ViaExit, id: number): { viaRelayId: number } | { viaExtraIds: number[] } {
  return s.viaRelayId ? addExtraBody(s, id) : { viaRelayId: id }
}

/** Exits that go through server id: as their primary relay, and as an 额外中转 (names, sorted). */
export function viaUsersOf(relays: readonly (Pick<Relay, 'id' | 'name'> & Partial<Pick<Relay, 'viaRelayId' | 'viaExtraIds'>>)[], id: number): { primary: string[], extra: string[] } {
  const others = relays.filter(r => r.id !== id)
  const sort = (l: string[]) => l.sort((a, b) => a.localeCompare(b, 'zh-CN'))
  return {
    primary: sort(others.filter(r => r.viaRelayId === id).map(r => r.name)),
    extra: sort(others.filter(r => (r.viaExtraIds ?? []).includes(id)).map(r => r.name)),
  }
}

/** 「服务器 A 经过它中转；服务器 B 把它当作额外中转」 ('' = none) */
export function viaUsersText(u: { primary: readonly string[], extra: readonly string[] }): string {
  const out: string[] = []
  if (u.primary.length)
    out.push(`服务器「${u.primary.join('」「')}」经过它中转`)
  if (u.extra.length)
    out.push(`服务器「${u.extra.join('」「')}」把它当作额外中转`)
  return out.join('；')
}
