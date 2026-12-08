// Pure helpers for 旁路由 (gateway / side-router) mode: identifier parsing, guidance text,
// discovered-client drafts and status wording. No Vue, no API calls: unit-tested with node:test.

import type {
  AccessMethod,
  ApplyResult,
  Device,
  DeviceActivity,
  DeviceInput,
  DiscoveredClient,
  GatewaySettings,
  GatewayState,
  OutboundRef,
  PreflightCheck,
  ServerAddress,
} from '../api/types.ts'

// ---------------------------------------------------------------------------
// Access method wording
// ---------------------------------------------------------------------------

/** "旁路由" / "HTTP" / "SOCKS5" */
export function accessLabel(access: AccessMethod | string | undefined): string {
  if (access === 'gateway')
    return '旁路由'
  return access === 'http' ? 'HTTP' : 'SOCKS5'
}

/** The device is reached through the proxy port (has live credentials). */
export function hasProxyAccess(d: Pick<Device, 'access'>): boolean {
  return d.access !== 'gateway'
}

/** The device has 旁路由 identifiers (IP / MAC), so captured LAN traffic is routed for it. */
export function isGatewayIdentified(d: Pick<Device, 'sourceIps' | 'sourceMacs'>): boolean {
  return (d.sourceIps?.length ?? 0) + (d.sourceMacs?.length ?? 0) > 0
}

/** "192.168.1.23、aa:bb:cc:dd:ee:ff" (IPs first), '' when none. */
export function identifiersText(d: Pick<Device, 'sourceIps' | 'sourceMacs'>, max = 2): string {
  const all = [...(d.sourceIps ?? []), ...(d.sourceMacs ?? [])]
  if (!all.length)
    return ''
  const head = all.slice(0, max).join('、')
  return all.length > max ? `${head} 等 ${all.length} 个` : head
}

/** Card subtitle: "192.168.1.23 · 旁路由" for gateway devices, "dev01 · SOCKS5" otherwise. */
export function deviceSubtitle(d: Pick<Device, 'access' | 'username' | 'sourceIps' | 'sourceMacs'>): string {
  if (d.access === 'gateway')
    return `${identifiersText(d) || '未填写 IP'} · 旁路由`
  const extra = isGatewayIdentified(d) ? ' + 旁路由' : ''
  return `${d.username} · ${accessLabel(d.access)}${extra}`
}

// ---------------------------------------------------------------------------
// IP / CIDR / MAC parsing (mirrors model.NormalizeSourceIP / NormalizeMAC; the
// server stays the authority and canonicalises again)
// ---------------------------------------------------------------------------

function parseIPv4(s: string): number[] | null {
  const parts = s.split('.')
  if (parts.length !== 4)
    return null
  const out: number[] = []
  for (const p of parts) {
    if (!/^\d{1,3}$/.test(p) || (p.length > 1 && p.startsWith('0')))
      return null
    const n = Number(p)
    if (n > 255)
      return null
    out.push(n)
  }
  return out
}

/** Canonical compressed IPv6 ("fd00::23"), or null. Uses the WHATWG URL parser (browser + node). */
function canonicalIPv6(s: string): string | null {
  if (!s.includes(':') || s.includes('%') || !/^[0-9a-f:.]+$/i.test(s))
    return null
  try {
    const h = new URL(`http://[${s}]/`).hostname
    return h.replace(/^\[|\]$/g, '')
  }
  catch {
    return null
  }
}

function v6Groups(canon: string): number[] {
  const [head, tail] = canon.includes('::') ? canon.split('::') : [canon, undefined]
  const h = head ? head.split(':') : []
  const t = tail !== undefined && tail !== '' ? tail.split(':') : []
  const fill = tail === undefined ? [] : Array.from({ length: 8 - h.length - t.length }, () => '0')
  return [...h, ...fill, ...t].map(x => Number.parseInt(x, 16))
}

function maskV4(o: number[], bits: number): string {
  const n = ((o[0] << 24) >>> 0) + (o[1] << 16) + (o[2] << 8) + o[3]
  const mask = bits === 0 ? 0 : (0xFFFFFFFF << (32 - bits)) >>> 0
  const m = (n & mask) >>> 0
  return [m >>> 24, (m >>> 16) & 255, (m >>> 8) & 255, m & 255].join('.')
}

function maskV6(groups: number[], bits: number): string {
  const out = groups.map((g, i) => {
    const lo = i * 16
    if (bits >= lo + 16)
      return g
    if (bits <= lo)
      return 0
    const keep = bits - lo
    return g & ((0xFFFF << (16 - keep)) & 0xFFFF)
  })
  return canonicalIPv6(out.map(g => g.toString(16)).join(':')) ?? ''
}

export interface ParsedIp {
  /** canonical: plain address, or masked prefix ("192.168.1.0/24") */
  value: string
  family: 'ipv4' | 'ipv6'
  /** true when value is a prefix (not a single address) */
  prefix: boolean
}

/**
 * Validates one 旁路由 IP identifier: a plain IPv4/IPv6 address or a CIDR. Returns the canonical
 * form (masked prefix; a full-length prefix becomes the plain address) or a Chinese error.
 * `minV4`/`minV6` are the shortest allowed prefixes.
 */
export function parseSourceIp(raw: string, minV4 = 8, minV6 = 32): ParsedIp | { error: string } {
  const s = raw.trim()
  if (!s)
    return { error: '请填写 IP 地址' }
  const [addr, bitsStr, ...rest] = s.split('/')
  if (rest.length)
    return { error: `「${s}」不是有效的 IP 或网段` }
  if (bitsStr !== undefined && !/^\d{1,3}$/.test(bitsStr))
    return { error: `「${s}」的掩码位数不对` }
  const v4 = parseIPv4(addr)
  if (v4) {
    const bits = bitsStr === undefined ? 32 : Number(bitsStr)
    if (bits > 32)
      return { error: `「${s}」的掩码位数不对（IPv4 最多 /32）` }
    if (bits < minV4)
      return { error: `「${s}」范围太大（IPv4 至少 /${minV4}）` }
    if (v4[0] === 127)
      return { error: `「${s}」是本机回环地址，不能用来识别设备` }
    if (v4.every(x => x === 0))
      return { error: `「${s}」不是有效的设备地址` }
    if (v4[0] >= 224)
      return { error: `「${s}」是组播/保留地址，不能用来识别设备` }
    return bits === 32
      ? { value: v4.join('.'), family: 'ipv4', prefix: false }
      : { value: `${maskV4(v4, bits)}/${bits}`, family: 'ipv4', prefix: true }
  }
  const v6 = canonicalIPv6(addr)
  if (v6) {
    // IPv4-mapped (::ffff:1.2.3.4) → treat as IPv4
    const mapped = /^::ffff:([0-9a-f]{1,4}):([0-9a-f]{1,4})$/.exec(v6)
    if (mapped && bitsStr === undefined) {
      const a = Number.parseInt(mapped[1], 16)
      const b = Number.parseInt(mapped[2], 16)
      return parseSourceIp([a >> 8, a & 255, b >> 8, b & 255].join('.'), minV4, minV6)
    }
    const bits = bitsStr === undefined ? 128 : Number(bitsStr)
    if (bits > 128)
      return { error: `「${s}」的掩码位数不对（IPv6 最多 /128）` }
    if (bits < minV6)
      return { error: `「${s}」范围太大（IPv6 至少 /${minV6}）` }
    if (v6 === '::1' || v6 === '::')
      return { error: `「${s}」不是有效的设备地址` }
    if (v6.startsWith('ff'))
      return { error: `「${s}」是组播地址，不能用来识别设备` }
    return bits === 128
      ? { value: v6, family: 'ipv6', prefix: false }
      : { value: `${maskV6(v6Groups(v6), bits)}/${bits}`, family: 'ipv6', prefix: true }
  }
  if (/^[0-9a-f]{2}([:-])[0-9a-f]{2}/i.test(s))
    return { error: `「${s}」看起来是 MAC 地址，请填到 MAC 一栏` }
  return { error: `「${s}」不是有效的 IP 或网段` }
}

/** Lowercase colon form ("aa:bb:cc:dd:ee:ff") or a Chinese error. Accepts : - . and bare hex. */
export function parseMac(raw: string): { value: string } | { error: string } {
  const s = raw.trim().toLowerCase()
  if (!s)
    return { error: '请填写 MAC 地址' }
  let hex = ''
  if (/^[0-9a-f]{2}([:-])(?:[0-9a-f]{2}\1){4}[0-9a-f]{2}$/.test(s))
    hex = s.replace(/[:-]/g, '')
  else if (/^[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}$/.test(s))
    hex = s.replace(/\./g, '')
  else if (/^[0-9a-f]{12}$/.test(s))
    hex = s
  else
    return { error: `「${raw.trim()}」不是有效的 MAC 地址（例如 3c:22:fb:12:34:56）` }
  if (/^0{12}$/.test(hex))
    return { error: `「${raw.trim()}」是全 0 地址，不是真实设备` }
  if (/^f{12}$/.test(hex))
    return { error: `「${raw.trim()}」是广播地址，不是真实设备` }
  if (Number.parseInt(hex.slice(0, 2), 16) & 1)
    return { error: `「${raw.trim()}」是组播地址，不是真实设备` }
  return { value: hex.match(/../g)!.join(':') }
}

export interface ParsedIdentifiers {
  ips: string[]
  macs: string[]
  errors: string[]
}

const MAC_LIKE = /^(?:[0-9a-f]{2}[:-]){5}[0-9a-f]{2}$|^[0-9a-f]{4}\.[0-9a-f]{4}\.[0-9a-f]{4}$|^[0-9a-f]{12}$/i

/**
 * Splits free text ("192.168.1.23, 3c-22-fb-12-34-56" on one or more lines) into IPs and MACs,
 * canonicalised and de-duplicated, plus Chinese errors for entries that are neither.
 */
export function parseIdentifiers(text: string | readonly string[]): ParsedIdentifiers {
  const tokens = (Array.isArray(text) ? text : [text])
    .flatMap(t => String(t).split(/[\s,，;；、]+/))
    .map(t => t.trim())
    .filter(Boolean)
  const out: ParsedIdentifiers = { ips: [], macs: [], errors: [] }
  for (const t of tokens) {
    if (MAC_LIKE.test(t)) {
      const m = parseMac(t)
      if ('error' in m)
        out.errors.push(m.error)
      else if (!out.macs.includes(m.value))
        out.macs.push(m.value)
      continue
    }
    const p = parseSourceIp(t)
    if ('error' in p)
      out.errors.push(p.error)
    else if (!out.ips.includes(p.value))
      out.ips.push(p.value)
  }
  return out
}

export const MAX_SOURCE_IPS = 32
export const MAX_SOURCE_MACS = 16

/** Why these identifiers cannot be saved for this access method, or ''. */
export function identifierProblem(access: AccessMethod, ips: readonly string[], macs: readonly string[]): string {
  if (access === 'gateway' && ips.length + macs.length === 0)
    return '旁路由设备至少需要填写一个 IP 或 MAC 地址'
  if (ips.length > MAX_SOURCE_IPS)
    return `IP 最多 ${MAX_SOURCE_IPS} 个`
  if (macs.length > MAX_SOURCE_MACS)
    return `MAC 最多 ${MAX_SOURCE_MACS} 个`
  return ''
}

/** LAN CIDR list for the gateway settings: prefixes only (a plain IP is rejected). */
export function parseLanCidrs(items: readonly string[]): { cidrs: string[], errors: string[] } {
  const cidrs: string[] = []
  const errors: string[] = []
  for (const raw of items.flatMap(t => t.split(/[\s,，;；]+/)).map(t => t.trim()).filter(Boolean)) {
    if (!raw.includes('/')) {
      errors.push(`「${raw}」需要写成网段形式，例如 192.168.1.0/24`)
      continue
    }
    const p = parseSourceIp(raw)
    if ('error' in p)
      errors.push(p.error)
    else if (!cidrs.includes(p.value))
      cidrs.push(p.value)
  }
  if (cidrs.length > 32)
    errors.push('局域网网段最多 32 个')
  return { cidrs, errors }
}

// ---------------------------------------------------------------------------
// Server IP for clients
// ---------------------------------------------------------------------------

/** IP that clients should use as gateway + DNS: server-detected, else the first private IPv4. */
export function gatewayServerIp(state: Pick<GatewayState, 'serverIp'> | null | undefined, addresses: readonly ServerAddress[] = []): string {
  if (state?.serverIp)
    return state.serverIp
  const v4 = addresses.filter(a => a.family === 'ipv4')
  return (v4.find(a => a.private) ?? v4[0])?.ip ?? ''
}

export interface LanSubnet {
  /** "255.255.254.0" */
  mask: string
  /** prefix length, e.g. 23 */
  bits: number
  /** masked network address, e.g. "192.168.0.0" */
  network: string
}

/**
 * The LAN prefix (from status/preflight lanCidrs) that contains serverIp, as a subnet mask.
 * IPv4 only; the narrowest matching prefix wins. null when unknown.
 */
export function lanSubnetFor(serverIp: string, cidrs: readonly string[] | null | undefined): LanSubnet | null {
  const ip = parseIPv4(serverIp)
  if (!ip)
    return null
  let best: LanSubnet | null = null
  for (const c of cidrs ?? []) {
    const [addr, len] = c.split('/')
    const net = parseIPv4(addr)
    const bits = Number(len)
    if (!net || len === undefined || !/^\d{1,2}$/.test(len) || bits < 1 || bits > 32)
      continue
    if (maskV4(ip, bits) !== maskV4(net, bits))
      continue
    if (!best || bits > best.bits)
      best = { bits, mask: maskV4([255, 255, 255, 255], bits), network: maskV4(net, bits) }
  }
  return best
}

/**
 * Guess for the main router: the first host of the LAN subnet containing serverIp
 * (.1 of a /24 when the subnet is unknown). Display hint only.
 */
export function guessRouterIp(serverIp: string, subnet?: LanSubnet | null): string {
  const v4 = parseIPv4(serverIp)
  if (!v4)
    return ''
  if (subnet && subnet.bits <= 30) {
    const o = parseIPv4(subnet.network)
    if (o)
      return [o[0], o[1], o[2], o[3] + 1].join('.')
  }
  return `${v4[0]}.${v4[1]}.${v4[2]}.1`
}

// ---------------------------------------------------------------------------
// Guidance: per client OS and per main router
// ---------------------------------------------------------------------------

export type GuideOs = 'windows' | 'macos' | 'ios' | 'android' | 'linux' | 'other'

export const GUIDE_OS: { key: GuideOs, label: string }[] = [
  { key: 'windows', label: 'Windows' },
  { key: 'macos', label: 'macOS' },
  { key: 'ios', label: 'iPhone / iPad' },
  { key: 'android', label: 'Android' },
  { key: 'linux', label: 'Linux' },
  { key: 'other', label: '电视 / 游戏机 / 其他' },
]

export interface GuideStep {
  text: string
  /** optional copyable command */
  code?: string
}

export interface GuideInput {
  /** switchyard host IP (gateway + DNS) */
  serverIp: string
  /** the client's current IP, when known */
  clientIp?: string
  /** the LAN subnet (lanSubnetFor); unknown → the /24 text is shown as an example */
  subnet?: LanSubnet | null
}

const EXAMPLE_MASK = '255.255.255.0'

/** "255.255.254.0" for a known subnet, else the /24 example mask with a hint. */
function maskText(subnet?: LanSubnet | null): string {
  return subnet ? subnet.mask : `${EXAMPLE_MASK}（示例，请填这台设备现在显示的子网掩码）`
}
function bitsText(subnet?: LanSubnet | null): string {
  return subnet ? String(subnet.bits) : '24（示例，请填这台设备现在显示的前缀长度）'
}

const PH_SERVER = '<服务器 IP>'

/** Shell command for Linux clients: point the default route + DNS at the server (until reboot). */
export function linuxGatewayCommands(serverIp: string): string {
  const ip = serverIp || PH_SERVER
  return [
    `sudo ip route replace default via ${ip}`,
    `echo 'nameserver ${ip}' | sudo tee /etc/resolv.conf`,
  ].join('\n')
}

/** nmcli variant that survives reboot (NetworkManager); the connection name is a placeholder. */
export function linuxNmcliCommands(serverIp: string, conn = '<连接名>'): string {
  const ip = serverIp || PH_SERVER
  const c = /^[\w.-]+$/.test(conn) ? conn : `"${conn.replace(/"/g, '\\"')}"`
  return [
    `nmcli connection show   # 先查看连接名`,
    `sudo nmcli connection modify ${c} ipv4.gateway ${ip} ipv4.dns ${ip} ipv4.ignore-auto-dns yes`,
    `sudo nmcli connection up ${c}`,
  ].join('\n')
}

/** Windows (admin cmd / PowerShell): static address + gateway + DNS via netsh. */
export function windowsGatewayCommands(serverIp: string, clientIp?: string, nic = 'WLAN', mask = EXAMPLE_MASK): string {
  const ip = serverIp || PH_SERVER
  const me = clientIp || '<本机 IP>'
  const n = nic.replace(/"/g, '')
  return [
    `netsh interface ip set address name="${n}" static ${me} ${mask} ${ip}`,
    `netsh interface ip set dns name="${n}" static ${ip}`,
  ].join('\n')
}

/** Undo for Windows (back to DHCP). */
export function windowsGatewayUndo(nic = 'WLAN'): string {
  const n = nic.replace(/"/g, '')
  return [`netsh interface ip set address name="${n}" dhcp`, `netsh interface ip set dns name="${n}" dhcp`].join('\n')
}

/** macOS: networksetup keeps the current IP and sets router + DNS manually. */
export function macosGatewayCommands(serverIp: string, clientIp?: string, service = 'Wi-Fi', mask = EXAMPLE_MASK): string {
  const ip = serverIp || PH_SERVER
  const me = clientIp || '<本机 IP>'
  const svc = `'${service.replace(/'/g, `'\\''`)}'`
  return [
    `networksetup -setmanual ${svc} ${me} ${mask} ${ip}`,
    `networksetup -setdnsservers ${svc} ${ip}`,
  ].join('\n')
}

/** Undo for macOS (back to DHCP). */
export function macosGatewayUndo(service = 'Wi-Fi'): string {
  const svc = `'${service.replace(/'/g, `'\\''`)}'`
  return [`networksetup -setdhcp ${svc}`, `networksetup -setdnsservers ${svc} empty`].join('\n')
}

/** Step-by-step guidance for one client OS (single device: change only that device). */
export function gatewayGuideSteps(os: GuideOs, i: GuideInput): GuideStep[] {
  const ip = i.serverIp || PH_SERVER
  const me = i.clientIp ? `（这台设备现在的 IP 是 ${i.clientIp}，保持不变即可）` : ''
  const mask = maskText(i.subnet)
  const cmdMask = i.subnet?.mask ?? EXAMPLE_MASK
  const exampleNote = i.subnet ? '' : '（命令里的 255.255.255.0 是示例，请换成这台设备现在的子网掩码）'
  switch (os) {
    case 'windows':
      return [
        { text: '打开「设置 → 网络和 Internet」，点当前使用的 Wi-Fi 或以太网，再点「硬件属性」旁边的「IP 分配 → 编辑」。' },
        { text: `改为「手动」，打开 IPv4：IP 地址填这台电脑现在的地址${me}，子网掩码 ${mask}（或前缀长度 ${bitsText(i.subnet)}）。` },
        { text: `「网关」填 ${ip}，「首选 DNS」也填 ${ip}，保存。` },
        { text: `也可以用「以管理员身份运行」的命令提示符一次设置好（WLAN 换成你的网卡名，可用 netsh interface show interface 查看）${exampleNote}：`, code: windowsGatewayCommands(i.serverIp, i.clientIp, 'WLAN', cmdMask) },
      ]
    case 'macos':
      return [
        { text: '打开「系统设置 → 网络」，选当前的 Wi-Fi（点「详细信息」）或以太网。' },
        { text: `在「TCP/IP」里把「配置 IPv4」改成「手动」，IP 地址填本机现在的地址${me}，子网掩码 ${mask}，「路由器」填 ${ip}。` },
        { text: `在「DNS」里删掉原有的 DNS 服务器，添加 ${ip}，点「好」。` },
        { text: `也可以在终端执行（Wi-Fi 换成你的网络服务名）${exampleNote}：`, code: macosGatewayCommands(i.serverIp, i.clientIp, 'Wi-Fi', cmdMask) },
      ]
    case 'ios':
      return [
        { text: '打开「设置 → 无线局域网」，点当前 Wi-Fi 右边的 ⓘ。' },
        { text: `「配置 IP」选「手动」：IP 地址填现在显示的地址${me}，子网掩码 ${mask}，「路由器」填 ${ip}。` },
        { text: `「配置 DNS」选「手动」，删掉原有服务器，添加 ${ip}。` },
        { text: '如果开着「私有无线局域网地址」，建议关掉或改成「固定」，否则 MAC 会变。' },
      ]
    case 'android':
      return [
        { text: '打开「设置 → WLAN」，长按当前 Wi-Fi 选「修改网络」（或点齿轮 → 高级选项）。' },
        { text: `「IP 设置」改为「静态」：IP 地址填现在的地址${me}，网关填 ${ip}，网络前缀长度 ${bitsText(i.subnet)}。` },
        { text: `「域名 1 / DNS 1」填 ${ip}，「DNS 2」留空，保存。` },
        { text: '关闭「私人 DNS」（设置 → 网络 → 私人 DNS → 关闭），否则域名分流可能不生效。' },
      ]
    case 'linux':
      return [
        { text: '临时生效（重启后恢复），在这台设备上执行：', code: linuxGatewayCommands(i.serverIp) },
        { text: '永久生效（使用 NetworkManager 的发行版，如 Ubuntu 桌面版）：', code: linuxNmcliCommands(i.serverIp) },
        { text: `服务器版 Ubuntu（netplan）：在 /etc/netplan/*.yaml 里把 routes 的 via 和 nameservers 都改成 ${ip}，然后 sudo netplan apply。` },
      ]
    default:
      return [
        { text: '在设备的「网络设置」里找到当前连接，把「IP 设置」改为「手动 / 静态」。' },
        { text: `IP 地址保持现在的${me}，子网掩码 ${mask}，「网关 / 路由器」填 ${ip}，「DNS」填 ${ip}。` },
        { text: '找不到这些设置的设备（部分电视盒子、游戏机），可以用下面「整个局域网」的方式在主路由上统一设置。' },
      ]
  }
}

export type RouterBrand = 'openwrt' | 'asus' | 'tplink' | 'xiaomi' | 'huawei' | 'other'

export const ROUTER_BRANDS: { key: RouterBrand, label: string }[] = [
  { key: 'openwrt', label: 'OpenWrt / iStoreOS' },
  { key: 'asus', label: '华硕 ASUS' },
  { key: 'tplink', label: 'TP-Link' },
  { key: 'xiaomi', label: '小米 / 红米' },
  { key: 'huawei', label: '华为 / 荣耀' },
  { key: 'other', label: '其他路由器' },
]

/** Whole-LAN setup on the main router's DHCP server (every device gets gateway + DNS = server). */
export function routerGuideSteps(brand: RouterBrand, serverIp: string): GuideStep[] {
  const ip = serverIp || PH_SERVER
  const common: GuideStep = { text: `改完后，让手机/电脑断开 Wi-Fi 再重连（或重启），它们拿到的网关和 DNS 就会变成 ${ip}。` }
  switch (brand) {
    case 'openwrt':
      return [
        { text: '登录 OpenWrt（LuCI），进入「网络 → 接口 → LAN → 编辑 → DHCP 服务器 → 高级设置」。' },
        { text: `在「DHCP 选项」里添加两行：3,${ip}（网关）和 6,${ip}（DNS），保存并应用。` },
        { text: '也可以在路由器的 SSH 里执行：', code: [`uci add_list dhcp.lan.dhcp_option='3,${ip}'`, `uci add_list dhcp.lan.dhcp_option='6,${ip}'`, 'uci commit dhcp', '/etc/init.d/dnsmasq restart'].join('\n') },
        common,
      ]
    case 'asus':
      return [
        { text: '登录路由器管理页，进入「内部网络（LAN）→ DHCP 服务器」。' },
        { text: `「默认网关」填 ${ip}；在「DNS 服务器 1」填 ${ip}（新版固件在「DNS 和 WINS 服务器设置」里）。` },
        { text: '点「应用本页面设置」。' },
        common,
      ]
    case 'tplink':
      return [
        { text: '登录路由器管理页，进入「应用管理 / 高级设置 → DHCP 服务器」（不同型号叫法略有不同）。' },
        { text: `「网关」填 ${ip}，「首选 DNS」填 ${ip}，保存。部分家用型号不能改网关，只能改 DNS，那就改用逐台设备设置。` },
        common,
      ]
    case 'xiaomi':
      return [
        { text: '小米/红米路由器的官方固件大多不支持修改 DHCP 下发的网关。' },
        { text: `建议：在「常用设置 → 局域网设置」里关闭 DHCP，再让 ${ip} 所在的主机或一台 OpenWrt 承担 DHCP；或者按上面的方法逐台设备手动设置。` },
        common,
      ]
    case 'huawei':
      return [
        { text: '登录路由器管理页（一般是 192.168.3.1），进入「更多功能 → 网络设置 → 局域网」。' },
        { text: `如果有「DHCP 网关 / DNS」选项，网关和首选 DNS 都填 ${ip}；没有这项的型号只能逐台设备设置。` },
        common,
      ]
    default:
      return [
        { text: '登录主路由管理页，找到「LAN / 局域网 / DHCP 服务器」设置。' },
        { text: `把 DHCP 下发的「默认网关」和「DNS」都改成 ${ip}，保存。` },
        { text: '如果路由器不允许修改网关，可以只在需要的设备上手动设置（见上面「单台设备」）。' },
        common,
      ]
  }
}

/** Advice shown with every guide. */
export const GATEWAY_TIPS = {
  reservation: '旁路由按 IP 识别设备：请在主路由的「DHCP 静态分配 / 地址保留」里给这台设备固定一个 IP，否则 IP 变了就会被当成陌生设备。',
  ipv6: '如果主路由开着 IPv6，设备可能直接走 IPv6 绕过旁路由。需要严格分流时，请在主路由或设备上关闭 IPv6。',
  rollback: '想恢复原样：把网关和 DNS 改回主路由的地址（或改回「自动 / DHCP」）即可，不会影响其他设备。',
  privateDns: '手机上的「私人 DNS / 加密 DNS」会绕过这里的 DNS，域名规则可能不生效，建议关闭。',
}

// ---------------------------------------------------------------------------
// Discovered clients → device draft
// ---------------------------------------------------------------------------

/** Display name for a discovered client: hostname, else "设备 192.168.1.37". */
export function discoveredName(c: Pick<DiscoveredClient, 'ip' | 'hostname'>): string {
  const h = c.hostname?.trim()
  return (h || `设备 ${c.ip}`).slice(0, 64)
}

/** POST /api/devices body for one-click "添加为设备". */
export function discoveredDeviceInput(c: Pick<DiscoveredClient, 'ip' | 'mac' | 'hostname'>, defaultOutbound: OutboundRef = 'direct', name?: string): DeviceInput {
  const mac = c.mac ? parseMac(c.mac) : null
  return {
    name: (name?.trim() || discoveredName(c)).slice(0, 64),
    note: '',
    access: 'gateway',
    username: '',
    password: '',
    defaultOutbound,
    enabled: true,
    rules: [],
    sourceIps: [c.ip],
    sourceMacs: mac && 'value' in mac ? [mac.value] : [],
  }
}

/** Discovered clients not yet covered by any device (client-side guard against a stale list). */
export function unclaimedClients<C extends Pick<DiscoveredClient, 'ip' | 'mac'>>(clients: readonly C[], devices: readonly Pick<Device, 'sourceIps' | 'sourceMacs'>[]): C[] {
  const ips = new Set(devices.flatMap(d => d.sourceIps ?? []))
  const macs = new Set(devices.flatMap(d => d.sourceMacs ?? []))
  return clients.filter(c => !ips.has(c.ip) && !(c.mac && macs.has(c.mac.toLowerCase())))
}

/** "12.3 KB" */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0)
    return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  let v = n
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${i === 0 ? v : v.toFixed(v < 10 ? 1 : 0)} ${units[i]}`
}

// ---------------------------------------------------------------------------
// Live traffic / status wording
// ---------------------------------------------------------------------------

export type TrafficState = 'seen' | 'recent' | 'waiting'

/**
 * Whether captured traffic from a gateway device is arriving: 'seen' = open connections now,
 * 'recent' = seen within `windowMs`, 'waiting' otherwise.
 */
export function gatewayTraffic(act: Pick<DeviceActivity, 'gatewayConnections' | 'gatewayLastSeen'> | undefined, nowMs = Date.now(), windowMs = 5 * 60_000): TrafficState {
  if (!act)
    return 'waiting'
  if ((act.gatewayConnections ?? 0) > 0)
    return 'seen'
  const t = act.gatewayLastSeen ? new Date(act.gatewayLastSeen).getTime() : Number.NaN
  if (!Number.isNaN(t) && nowMs - t <= windowMs && new Date(t).getFullYear() >= 2000)
    return 'recent'
  return 'waiting'
}

/** Short state for the 旁路由 switch / status line. */
export function gatewayStatusText(st: Pick<GatewayState, 'enabled' | 'active' | 'error'> | null | undefined): { tone: 'ok' | 'warn' | 'off', text: string } {
  if (!st || !st.enabled)
    return { tone: 'off', text: '未开启' }
  if (st.active)
    return { tone: 'ok', text: '运行中' }
  return { tone: 'warn', text: st.error ? `已开启但未生效：${st.error}` : '已开启但未生效' }
}

/** One-line explanation under the 断网保护 switch. */
export const KILL_SWITCH_HINT = 'Switchyard 重启、升级或异常退出时，局域网设备会断网而不是直接连出去'

/**
 * Status line of the 断网保护 switch. `settings.killSwitch` absent = on (server default);
 * `state` is GatewayState.killSwitch (absent on older servers → no status).
 * Every 'warn' status offers 「重试」 (re-apply): e.g. after installing nftables the
 * guard is only installed by the next apply.
 */
export function killSwitchStatus(
  settings: Pick<GatewaySettings, 'enabled' | 'killSwitch'> | null | undefined,
  state: Pick<GatewayState, 'killSwitch'> | null | undefined,
): { tone: 'ok' | 'warn' | 'off', label: string, detail: string } {
  const ks = state?.killSwitch
  const on = settings?.killSwitch !== false
  if (!on || !settings?.enabled) {
    // A failed removal leaves LAN clients blocked: say so.
    if (ks && !ks.wanted && ks.active && ks.error)
      return { tone: 'warn', label: '没有关闭', detail: ks.error }
    if (!on)
      return { tone: 'off', label: '已关闭', detail: 'Switchyard 重启或升级时，局域网设备会直接连出去（不经过代理）' }
    return { tone: 'off', label: '未生效', detail: '开启旁路由后生效' }
  }
  if (!ks)
    return { tone: 'off', label: '', detail: '' }
  if (ks.active && !ks.error)
    return { tone: 'ok', label: '已生效', detail: '' }
  return { tone: 'warn', label: '没有生效', detail: ks.error || '等待下一次应用配置' }
}

/** Whether the 断网保护 status line offers 「重试」 (re-apply). */
export function killSwitchCanRetry(s: Pick<ReturnType<typeof killSwitchStatus>, 'tone'>): boolean {
  return s.tone === 'warn'
}

/** Apply banner content for a gateway apply that fell back to proxy-only, or null. */
export function gatewayApplyWarning(a: Pick<ApplyResult, 'gateway'> | null | undefined): { title: string, detail: string } | null {
  const g = a?.gateway
  if (!g || !g.requested || g.active)
    return null
  return { title: '旁路由没有生效（代理模式不受影响）', detail: g.error || '主机检查未通过，请到「旁路由」页查看。' }
}

/** Preflight checks ordered fail → warn → ok (stable within a group). */
export function sortPreflight<C extends Pick<PreflightCheck, 'status'>>(checks: readonly C[]): C[] {
  const rank = { fail: 0, warn: 1, ok: 2 } as Record<string, number>
  return checks.map((c, i) => ({ c, i })).sort((a, b) => (rank[a.c.status] ?? 3) - (rank[b.c.status] ?? 3) || a.i - b.i).map(x => x.c)
}

const FIX_CMD = /^(?:sudo |echo |printf |modprobe |iptables |ip6tables |nft |sysctl |systemctl |ufw |docker |curl |bash |cat |tee |\.\/)/
const FIX_INSTALL = /^(?:sudo )?(?:bash )?(?:\.\/)?install\.sh(?: --[\w-]+(?:=\S+)?)*$/
const CJK = /[\u3000-\u303F\u3400-\u9FFF\uFF00-\uFFEF]/

/** A shell command line: known command prefix, and no Chinese prose (outside a trailing # comment). */
function isFixCommand(line: string): boolean {
  const body = line.replace(/\s+#.*$/, '')
  if (CJK.test(body))
    return false
  return FIX_CMD.test(body) || FIX_INSTALL.test(body)
}

/**
 * Split a fix hint into text lines and command lines (lines that look like shell commands).
 * "执行：<cmd>" / "ufw：<cmd>" style lines contribute the command; the prose before it stays text.
 */
export function splitFix(fix: string): { text: string[], code: string[] } {
  const text: string[] = []
  const code: string[] = []
  for (const raw of fix.split('\n')) {
    const line = raw.trim()
    if (!line)
      continue
    if (isFixCommand(line)) {
      code.push(line)
      continue
    }
    // "<prose>：<command>" — the command after the last full-width/ASCII colon followed by a command
    const m = /^(.*?)[：:]\s*([^：]+)$/.exec(line)
    if (m && isFixCommand(m[2].trim())) {
      const lead = m[1].trim()
      if (lead && !/^(?:执行|运行|命令)$/.test(lead))
        text.push(`${lead}：`)
      code.push(m[2].trim())
      continue
    }
    text.push(line)
  }
  return { text, code }
}

/** Suggestions for a failed 旁路由 device check (server error texts in docs/API.md v0.5). */
export function gatewayCheckSuggestions(error: string, serverIp = ''): { text: string, action: 'gateway' | 'none' }[] {
  const ip = serverIp || PH_SERVER
  if (error.includes('未开启'))
    return [{ text: '旁路由模式还没开启：到「旁路由」页打开开关。', action: 'gateway' }]
  if (error.includes('未生效'))
    return [{ text: '旁路由开着但没生效，通常是主机检查没通过：到「旁路由」页按提示修复。', action: 'gateway' }]
  return [
    { text: `在这台设备上确认：网关（路由器）和 DNS 都设成了 ${ip}，然后断开网络重连一次。`, action: 'none' },
    { text: '确认这台设备当前的 IP 和这里填写的一致（主路由重新分配 IP 后会对不上，建议做 DHCP 地址保留）。', action: 'none' },
    { text: '在设备上随便打开一个网页产生流量，再点「重新检测」。', action: 'none' },
    { text: GATEWAY_TIPS.ipv6, action: 'none' },
  ]
}

// ---------------------------------------------------------------------------
// 旁路由 page tabs (v0.35): ?tab= on /gateway
// ---------------------------------------------------------------------------

/** '' = 检测与开启 (the default, no query): what a first visit and every old /gateway link land on */
export type GatewayTab = '' | 'devices' | 'dns' | 'network'

/** in this order; 本地解析 only on a server that knows the setting (see gatewayTabs) */
export const GATEWAY_TABS: readonly { key: GatewayTab, label: string }[] = [
  { key: '', label: '检测与开启' },
  { key: 'devices', label: '接入设备' },
  { key: 'dns', label: '本地解析' },
  { key: 'network', label: '网络' },
]

/** the tabs this server has: an older one without 本地解析 has no 本地解析 tab */
export function gatewayTabs(hasLocalDns: boolean): readonly { key: GatewayTab, label: string }[] {
  return hasLocalDns ? GATEWAY_TABS : GATEWAY_TABS.filter(t => t.key !== 'dns')
}

/** ?tab= → tab; anything unknown (or ?tab=dns on an older server) is the default tab */
export function gatewayTabFrom(q: unknown, hasLocalDns: boolean): GatewayTab {
  const t = typeof q === 'string' ? q : ''
  return gatewayTabs(hasLocalDns).some(x => x.key === t) ? t as GatewayTab : ''
}

/**
 * The page's shared draft fields, by the tab that edits them (the 检测与开启 switches save at
 * once and are not in the draft). A tab whose fields differ from the saved ones gets a dot.
 */
export const GATEWAY_TAB_FIELDS = {
  devices: ['unknownPolicy', 'unknownOutbound'],
  dns: ['localDns'],
  network: ['lanCidrs', 'lanInterface', 'remoteDns', 'tunAddress', 'dnsIpv4Only'],
} as const satisfies Record<Exclude<GatewayTab, ''>, readonly string[]>

/** tabs with unsaved edits (same JSON comparison as useDraft) */
export function gatewayDirtyTabs(draft: Record<string, unknown>, saved: Record<string, unknown>): Set<GatewayTab> {
  const out = new Set<GatewayTab>()
  for (const [tab, keys] of Object.entries(GATEWAY_TAB_FIELDS)) {
    if (keys.some(k => JSON.stringify(draft[k]) !== JSON.stringify(saved[k])))
      out.add(tab as GatewayTab)
  }
  return out
}
