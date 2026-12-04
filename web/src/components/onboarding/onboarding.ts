// Pure helpers for the guided UI (quick-start checklist, add-device wizard,
// connection check). No Vue, no API calls: unit-tested with node:test.

import type { ApiError } from '../../api/http.ts'
import type { AccessMethod, Device, DeviceActivity, DeviceCheck, DeviceCheckResult, DeviceInput, Node, OutboundRef, Rule, ServerAddress } from '../../api/types.ts'
import type { ModeKey } from '../../utils/presets.ts'
import { defaultExitText, profileRouteSentence } from '../../utils/deviceProfile.ts'
import { sanitizeBackups, withBackups } from '../../utils/failover.ts'
import { pickFastestHealthy } from '../../utils/outbound.ts'
import { addPack, buildMode, MODES, RETIRED_PROXY_NOTES, RULE_PACKS } from '../../utils/presets.ts'

// ---------------------------------------------------------------------------
// Server addresses
// ---------------------------------------------------------------------------

export interface AddressChoice {
  value: string
  label: string
  hint: string
  private: boolean
}

/**
 * One-click publicHost choices: private IPv4, private IPv6, public IPv4, public IPv6,
 * then the host the browser used to open the UI (if it is not loopback and not already listed).
 */
export function addressChoices(addresses: readonly ServerAddress[], pageHost = ''): AddressChoice[] {
  const rank = (a: ServerAddress) => (a.private ? 0 : 2) + (a.family === 'ipv4' ? 0 : 1)
  const sorted = [...addresses].sort((a, b) => rank(a) - rank(b))
  const out: AddressChoice[] = []
  const seen = new Set<string>()
  for (const a of sorted) {
    if (seen.has(a.ip))
      continue
    seen.add(a.ip)
    out.push({
      value: a.ip,
      label: a.ip,
      hint: [a.interface, a.private ? '内网' : '公网', a.family === 'ipv6' ? 'IPv6' : ''].filter(Boolean).join(' · '),
      private: a.private,
    })
  }
  const h = pageHost.replace(/^\[|\]$/g, '')
  if (h && !seen.has(h) && !isLoopback(h))
    out.push({ value: h, label: h, hint: '当前浏览器访问的地址', private: false })
  return out
}

export function isLoopback(host: string): boolean {
  return host === 'localhost' || host === '::1' || host.startsWith('127.')
}

const HOST_HINT = '只填 IP 或域名，不要带端口和 http://（端口在“代理端口”里单独设置）'

/**
 * Why a publicHost value would break the generated commands, or '' when it is fine.
 * Empty is allowed (means "not set"); bare IPv6 (with or without brackets) is allowed.
 */
export function publicHostProblem(raw: string): string {
  const s = raw.trim()
  if (!s)
    return ''
  if (s.includes('://') || /^https?:/i.test(s))
    return HOST_HINT
  if (/\s/.test(s))
    return '地址里不能有空格'
  if (s.includes('/') || s.includes('@'))
    return HOST_HINT
  if (s.length > 253)
    return '地址太长了'
  const colons = (s.match(/:/g) ?? []).length
  if (s.startsWith('[')) {
    // "[v6]" ok; "[v6]:port" not
    if (/^\[[0-9a-f:.%a-z]+\]$/i.test(s))
      return ''
    return HOST_HINT
  }
  if (colons === 1)
    return HOST_HINT // host:port
  if (colons >= 2)
    return /^[0-9a-f:.%a-z]+$/i.test(s) ? '' : '地址格式不对，请检查'
  if (!/^[\w.-]+$/.test(s))
    return '地址里有不支持的字符，只能用字母、数字、点和横线'
  return ''
}

// ---------------------------------------------------------------------------
// Getting-started checklist (首页 「接下来做这几步就能用了」)
// ---------------------------------------------------------------------------

/** host = optional step 0 「确认服务器地址」 (only when there is not exactly one private IP) */
export type StepKey = 'host' | 'node' | 'device' | 'check'

/** How the user connects devices: proxy account (SOCKS5/HTTP) or 旁路由 (gateway + DNS). */
export type OnboardingMode = 'proxy' | 'gateway'

export interface ChecklistInput {
  /** show step 0 「确认服务器地址」 (several or no private IPs detected) */
  needsHost?: boolean
  publicHost: string
  nodes: number
  devices: number
  /** a device passed its check, or a 旁路由 device sent traffic (server truth) */
  checked: boolean
  /** the user chose to continue without nodes */
  skipNodes: boolean
  /** health is bad: 「检测能不能上网」 is never done */
  blocked?: boolean
}

export interface StepState {
  key: StepKey
  done: boolean
  /** done because the user skipped it */
  skipped: boolean
}

export function checklistSteps(i: ChecklistInput): StepState[] {
  const out: StepState[] = []
  if (i.needsHost)
    out.push({ key: 'host', done: !!i.publicHost.trim(), skipped: false })
  out.push(
    { key: 'node', done: i.nodes > 0 || i.skipNodes, skipped: i.nodes === 0 && i.skipNodes },
    { key: 'device', done: i.devices > 0, skipped: false },
    { key: 'check', done: i.checked && i.devices > 0 && !i.blocked, skipped: false },
  )
  return out
}

/** Index of the first unfinished step, or -1 when all are done. */
export function currentStep(steps: readonly StepState[]): number {
  return steps.findIndex(s => !s.done)
}

/** Private IPv4 addresses of the server (the ones LAN devices can use). */
export function privateIpv4(addresses: readonly ServerAddress[]): string[] {
  return [...new Set(addresses.filter(a => a.private && a.family === 'ipv4').map(a => a.ip))]
}

/** The address to save silently: the only private IPv4, else null (ask the user). */
export function autoHost(addresses: readonly ServerAddress[]): string | null {
  const ips = privateIpv4(addresses)
  return ips.length === 1 ? ips[0]! : null
}

/**
 * The device works (server truth): its last check passed, or — 旁路由 — traffic from it
 * was seen. Disabled devices never count.
 */
export function deviceWorking(
  d: Pick<Device, 'enabled' | 'access'> & { lastCheck: Pick<DeviceCheck, 'ok'> | null },
  act?: Pick<DeviceActivity, 'online' | 'connections'> & Partial<Pick<DeviceActivity, 'gatewayConnections' | 'gatewayLastSeen'>>,
): boolean {
  if (!d.enabled)
    return false
  if (d.lastCheck?.ok)
    return true
  if (d.access === 'gateway' && act)
    return (act.gatewayConnections ?? 0) > 0 || !!act.gatewayLastSeen
  return false
}

// ---------------------------------------------------------------------------
// Node picker
// ---------------------------------------------------------------------------

/** Enabled nodes, fastest first; untested after tested ones; timed-out last. */
export function sortNodesForPick(nodes: readonly Node[]): Node[] {
  const bucket = (n: Node) => n.latencyMs === null ? 1 : n.latencyMs < 0 ? 2 : 0
  return nodes
    .filter(n => n.enabled)
    .map((n, i) => ({ n, i }))
    .sort((a, b) => {
      const d = bucket(a.n) - bucket(b.n)
      if (d)
        return d
      if (bucket(a.n) === 0)
        return (a.n.latencyMs as number) - (b.n.latencyMs as number)
      return a.i - b.i
    })
    .map(x => x.n)
}

/** Default node for the wizard: the fastest healthy node; never a timed-out one while another works. */
export function defaultNode(nodes: readonly Node[]): Node | undefined {
  return pickFastestHealthy(nodes)
}

// ---------------------------------------------------------------------------
// Add-device wizard: 怎么上网
// ---------------------------------------------------------------------------

export interface Basics {
  name: string
  note: string
  access: AccessMethod
  username: string
  password: string
  /** v0.5 旁路由 identifiers (canonical, see utils/gateway parseIdentifiers) */
  sourceIps: string[]
  sourceMacs: string[]
}

export function emptyBasics(access: AccessMethod = 'socks5'): Basics {
  return { name: '', note: '', access, username: '', password: '', sourceIps: [], sourceMacs: [] }
}

export interface RouteChoice {
  mode: ModeKey
  node: OutboundRef | undefined
  packs: string[]
  blockAds: boolean
}

export function defaultRouteChoice(): RouteChoice {
  const rec = MODES.find(m => m.recommended) ?? MODES[0]
  return { mode: rec.key, node: undefined, packs: ['ai', 'dev'], blockAds: false }
}

/** Why the wizard cannot continue yet, or '' when the choice is complete. */
export function routeChoiceProblem(c: RouteChoice): string {
  const m = MODES.find(x => x.key === c.mode)
  if (!m)
    return '请选择上网方式'
  if (m.needsNode && !c.node)
    return '请选择一个节点（没有节点可以改用“全部直连”）'
  if (m.pickPacks && c.packs.length === 0)
    return '请至少勾选一项走代理的服务'
  return ''
}

/** Rules + default outbound for the chosen route (what devicesApi.create gets). */
export function buildRoute(c: RouteChoice): { rules: Rule[], defaultOutbound: OutboundRef } {
  return buildMode(c.mode, { node: c.node ?? 'direct', blockAds: c.blockAds, packs: c.packs })
}

/** POST /api/devices body for the wizard; empty username/password are generated by the server. */
export function wizardDeviceInput(b: Basics, c: RouteChoice): DeviceInput {
  const { rules, defaultOutbound } = buildRoute(c)
  const gateway = b.access === 'gateway'
  return {
    name: b.name.trim(),
    note: b.note.trim(),
    access: b.access,
    username: b.username.trim(),
    // 旁路由 devices never use the password; let the server generate one
    password: gateway ? '' : b.password,
    defaultOutbound,
    enabled: true,
    rules,
    // the wizard only shows identifiers on the 旁路由 path; never send leftovers for a proxy device
    sourceIps: gateway ? [...(b.sourceIps ?? [])] : [],
    sourceMacs: gateway ? [...(b.sourceMacs ?? [])] : [],
  }
}

// ---------------------------------------------------------------------------
// Rule preview
// ---------------------------------------------------------------------------

const NOTE_NAMES: Record<string, string> = {
  局域网直连: '内网',
  去广告: '广告',
  国内直连: '国内网站',
  '禁止 SMTP': '发邮件端口（25/465/587）',
}

function matchSummary(r: Rule): string {
  const m = r.match
  const parts: string[] = []
  const take = (xs: unknown[] | undefined) => xs && xs.length ? xs.slice(0, 2).join('、') + (xs.length > 2 ? ' 等' : '') : ''
  for (const v of [take(m.domainSuffix), take(m.domain), take(m.geosite), take(m.ipCidr), take(m.port)]) {
    if (v)
      parts.push(v)
  }
  return parts[0] ?? '自定义规则'
}

/** Short human name for what a rule matches ("国内网站", "AI 服务", "openai.com 等"). */
export function ruleSubject(r: Rule): string {
  if (r.note)
    return NOTE_NAMES[r.note] ?? r.note
  return matchSummary(r)
}

export interface PreviewLine {
  subject: string
  outbound: OutboundRef
  label: string
}

/** "内网 → 直连 / 国内网站 → 直连 / 其他 → 美国-01" */
export function rulePreview(rules: readonly Rule[], defaultOutbound: OutboundRef, label: (ref: OutboundRef) => string): PreviewLine[] {
  const lines: PreviewLine[] = rules
    .filter(r => r.enabled)
    .map(r => ({ subject: ruleSubject(r), outbound: r.outbound, label: label(r.outbound) }))
  lines.push({ subject: lines.length ? '其他' : '全部', outbound: defaultOutbound, label: label(defaultOutbound) })
  return lines
}

// ---------------------------------------------------------------------------
// Connection check
// ---------------------------------------------------------------------------

const COUNTRIES: Record<string, string> = {
  CN: '中国',
  HK: '中国香港',
  TW: '中国台湾',
  MO: '中国澳门',
  US: '美国',
  JP: '日本',
  KR: '韩国',
  SG: '新加坡',
  GB: '英国',
  DE: '德国',
  FR: '法国',
  NL: '荷兰',
  CA: '加拿大',
  AU: '澳大利亚',
  RU: '俄罗斯',
  IN: '印度',
  TH: '泰国',
  VN: '越南',
  MY: '马来西亚',
  ID: '印度尼西亚',
  PH: '菲律宾',
  TR: '土耳其',
  AE: '阿联酋',
  IT: '意大利',
  ES: '西班牙',
  SE: '瑞典',
  CH: '瑞士',
  PL: '波兰',
  FI: '芬兰',
  IE: '爱尔兰',
  BR: '巴西',
  AR: '阿根廷',
  MX: '墨西哥',
  ZA: '南非',
  NZ: '新西兰',
  UA: '乌克兰',
  IL: '以色列',
}

/** Cloudflare "loc" code → Chinese name ("US" → "美国"); unknown codes are returned as-is. */
export function countryName(code: string): string {
  const c = code.trim().toUpperCase()
  if (!c)
    return '未知'
  return COUNTRIES[c] ?? c
}

export type SuggestionAction = 'nodes' | 'latency' | 'overview' | 'enable' | 'rules' | 'settings' | 'gateway' | 'none'

export interface Suggestion {
  text: string
  action: SuggestionAction
}

const SUGGEST = {
  overview: { text: '代理程序 sing-box 没在运行：到首页看看运行状态，点“重新启动”试试。', action: 'overview' },
  auth: { text: '代理认证失败：如果刚重置过密码或刚改过设备，请等几秒让配置生效后再检测；仍失败就到首页点“重新启动”。', action: 'overview' },
  checkUrl: { text: '代理本身是通的，是“出口检测地址”不合适：到设置里把它改回 https://www.cloudflare.com/cdn-cgi/trace。', action: 'settings' },
  block: { text: '检测网站被你的规则或默认出口设成了“拦截”。把默认出口改成直连或某个节点再试。', action: 'rules' },
  swapNode: { text: '当前节点可能已失效：在“上网方式”里换一个节点再检测。', action: 'none' },
  latency: { text: '去节点页点“测速”，挑一个延迟正常（绿色/黄色）的节点。', action: 'latency' },
  directNet: { text: '当前是直连：请确认服务器本身能访问外网（在服务器上执行 curl https://www.cloudflare.com 试试）。', action: 'none' },
  directUrl: { text: '如果服务器只是访问不了检测网站，可以在设置里更换“出口检测地址”。', action: 'settings' },
  generic: { text: '检查 sing-box 是否在运行、最近一次配置是否应用成功。', action: 'overview' },
} satisfies Record<string, Suggestion>

/** Concrete next steps for a failed check (result body with ok=false). */
export function checkSuggestions(r: Pick<DeviceCheckResult, 'error' | 'outbound'>): Suggestion[] {
  const err = r.error || ''
  const viaNode = !!r.outbound?.startsWith('node:')
  // Known server messages first (internal/api/easy.go classifyProbe); each has one real cause.
  if (/未运行|没有监听/.test(err))
    return [SUGGEST.overview]
  if (/407|认证/.test(err))
    return [SUGGEST.auth]
  if (r.outbound === 'block' || err.includes('拦截'))
    return [SUGGEST.block]
  if (err.includes('检测地址') && !/^(?:节点连接|直连)失败/.test(err))
    return [SUGGEST.checkUrl]
  const out: Suggestion[] = []
  if (viaNode)
    out.push(SUGGEST.swapNode, SUGGEST.latency)
  else if (r.outbound === 'direct')
    out.push(SUGGEST.directNet, SUGGEST.directUrl)
  if (err.includes('检测地址返回 HTTP'))
    out.push(SUGGEST.directUrl)
  out.push(SUGGEST.generic)
  return dedupeSuggestions(out)
}

/** Drop repeated suggestions (same text, or same link action other than 'none'). */
export function dedupeSuggestions(xs: readonly Suggestion[]): Suggestion[] {
  const seen = new Set<string>()
  return xs.filter((s) => {
    const k = s.action === 'none' ? `t:${s.text}` : `a:${s.action}`
    if (seen.has(k))
      return false
    seen.add(k)
    return true
  })
}

/** Suggestions when the check request itself was refused (HTTP 409 / 503 / other). */
export function checkErrorSuggestions(err: Pick<ApiError, 'status' | 'message'>): { message: string, suggestions: Suggestion[] } {
  if (err.status === 409)
    return { message: err.message || '设备已停用', suggestions: [{ text: '这台设备已停用，先把它启用再检测。', action: 'enable' }] }
  if (err.status === 503) {
    return {
      message: 'sing-box 没有在运行，代理暂时不可用',
      suggestions: [{ text: '到首页看看运行状态，点“重新启动”试试。', action: 'overview' }],
    }
  }
  return { message: err.message || '检测请求失败', suggestions: [{ text: '检查管理后台与服务器的连接后重试。', action: 'none' }] }
}

// ---------------------------------------------------------------------------
// 上网方式 on an existing device (设备详情 → 上网方式)
// ---------------------------------------------------------------------------

/** Rule notes owned by the presets (switching 上网方式 rewrites them, everything else is kept). */
const BASE_NOTES = new Set(['局域网直连', '去广告', '国内直连', '更多国内网站', '国内 IP'])
const PROXY_PACKS = RULE_PACKS.filter(p => p.target === 'proxy')
const PROXY_NOTES = new Set([...PROXY_PACKS.flatMap(p => p.rules.map(r => r.note)), ...RETIRED_PROXY_NOTES])

export type RouteMode = ModeKey | 'custom'

const isExit = (ref: OutboundRef) => ref !== 'direct' && ref !== 'block'

/** Which preset a device's rules + default outbound look like ('custom' when none fits). */
export function detectMode(rules: readonly Rule[] | null | undefined, defaultOutbound: OutboundRef): RouteMode {
  const rs = (rules ?? []).filter(r => r.enabled)
  const notes = new Set(rs.map(r => r.note))
  if (defaultOutbound === 'block')
    return 'custom'
  if (isExit(defaultOutbound))
    return notes.has('国内直连') ? 'smart' : 'proxy-all'
  if (rs.some(r => PROXY_NOTES.has(r.note) && isExit(r.outbound)))
    return 'only-sites'
  if (rs.every(r => BASE_NOTES.has(r.note) || r.outbound === 'direct'))
    return 'direct-all'
  return 'custom'
}

/** Pack keys of the proxy packs present in the list (only-sites selection): by note, as they are added and removed. */
export function proxyPackKeys(rules: readonly Rule[] | null | undefined): string[] {
  const notes = new Set((rules ?? []).map(r => r.note))
  return PROXY_PACKS.filter(p => p.rules.every(r => notes.has(r.note))).map(p => p.key)
}

/** The node the device goes out through: default outbound, or (only-sites) the packs' outbound. */
export function routeExit(rules: readonly Rule[] | null | undefined, defaultOutbound: OutboundRef): OutboundRef | null {
  if (isExit(defaultOutbound))
    return defaultOutbound
  const r = (rules ?? []).find(x => x.enabled && PROXY_NOTES.has(x.note) && isExit(x.outbound))
  return r?.outbound ?? null
}

/**
 * Switch an existing device to another preset. The preset's own rules (局域网直连 / 去广告 /
 * 国内直连, and the proxy packs when leaving or entering only-sites) are rebuilt; the user's
 * other rules are kept in place. 去广告 stays on if it was on.
 */
export function switchMode(
  rules: readonly Rule[] | null | undefined,
  defaultOutbound: OutboundRef,
  mode: ModeKey,
  exit: OutboundRef | null,
): { rules: Rule[], defaultOutbound: OutboundRef } {
  const cur = rules ?? []
  const was = detectMode(cur, defaultOutbound)
  const blockAds = cur.some(r => r.note === '去广告')
  const touchPacks = was === 'only-sites' || mode === 'only-sites'
  const prevPacks = proxyPackKeys(cur)
  const packs = mode === 'only-sites' ? (prevPacks.length ? prevPacks : ['ai', 'dev']) : []
  const node = exit ?? routeExit(cur, defaultOutbound) ?? 'direct'
  const built = buildMode(mode, { node, blockAds, packs })
  let out: Rule[] = cur.filter(r => !BASE_NOTES.has(r.note) && !(touchPacks && PROXY_NOTES.has(r.note)))
  for (const r of built.rules) {
    const pack = RULE_PACKS.find(p => p.rules.some(x => x.note === r.note))
    if (pack)
      out = addPack(out, pack, r.outbound)
  }
  return { rules: out, defaultOutbound: built.defaultOutbound }
}

/**
 * Point the device at another node, keeping its preset. v0.16: in only-sites the exit rules
 * get `backups` (default: their own 备用节点), sanitized against the new exit; the device's own
 * 备用节点 are handled by withRouteBackups.
 */
export function setRouteExit(
  rules: readonly Rule[] | null | undefined,
  defaultOutbound: OutboundRef,
  exit: OutboundRef,
  backups?: readonly OutboundRef[],
): { rules: Rule[], defaultOutbound: OutboundRef } {
  const cur = rules ?? []
  if (detectMode(cur, defaultOutbound) === 'only-sites') {
    const old = routeExit(cur, defaultOutbound)
    return {
      rules: cur.map(r => PROXY_NOTES.has(r.note) && r.outbound === old
        ? withBackups({ ...r, outbound: exit }, sanitizeBackups(exit, backups ?? r.backups))
        : r),
      defaultOutbound,
    }
  }
  return { rules: [...cur], defaultOutbound: exit }
}

/** v0.16: a 上网方式 change with the device's 备用节点 (PUT together with defaultOutbound) */
export interface RouteChange {
  rules: Rule[]
  defaultOutbound: OutboundRef
  backupOutbounds: OutboundRef[]
}

/**
 * v0.16 备用节点 of the node the device goes out through (routeExit): the device's own list
 * when the default outbound is that node, else (only-sites) the first exit rule's.
 */
export function routeBackups(rules: readonly Rule[] | null | undefined, defaultOutbound: OutboundRef, backupOutbounds: readonly OutboundRef[] | null | undefined): OutboundRef[] {
  if (isExit(defaultOutbound))
    return sanitizeBackups(defaultOutbound, backupOutbounds)
  const r = (rules ?? []).find(x => x.enabled && PROXY_NOTES.has(x.note) && isExit(x.outbound))
  return r ? sanitizeBackups(r.outbound, r.backups) : []
}

/**
 * v0.16: give the route's exit these 备用节点 (sanitized). With a node as default outbound they
 * become the device's backupOutbounds; in only-sites the exit rules (the proxy packs going
 * through routeExit) carry them and the device's list is []. 全部直连 → none anywhere new.
 */
export function withRouteBackups(next: { rules: readonly Rule[], defaultOutbound: OutboundRef }, backups: readonly OutboundRef[] | null | undefined): RouteChange {
  const exit = routeExit(next.rules, next.defaultOutbound)
  const list = exit ? sanitizeBackups(exit, backups) : []
  if (isExit(next.defaultOutbound))
    return { rules: [...next.rules], defaultOutbound: next.defaultOutbound, backupOutbounds: sanitizeBackups(next.defaultOutbound, backups) }
  return {
    rules: next.rules.map(r => exit && PROXY_NOTES.has(r.note) && r.outbound === exit ? withBackups(r, list) : r),
    defaultOutbound: next.defaultOutbound,
    backupOutbounds: [],
  }
}

export const MODE_LABELS: Record<RouteMode, string> = {
  'smart': '国内直连，国外走代理',
  'proxy-all': '全部走代理',
  'only-sites': '只有指定网站走代理',
  'direct-all': '全部直连',
  'custom': '自定义规则',
}

/** Pack labels joined for sentences: "AI 服务、开发工具". */
export function packLabels(keys: readonly string[]): string {
  return keys.map(k => RULE_PACKS.find(p => p.key === k)?.label ?? k).join('、')
}

/**
 * One-line description of how a device goes online.
 * short (header):  「国内直连 · 其他走 美国-01」
 * long (wizard):   「国内网站直连，其他走 美国-01」
 */
export function routeSentence(mode: RouteMode, exitLabel: string, packs: readonly string[] = [], style: 'short' | 'long' = 'short'): string {
  const exit = exitLabel || '（还没选节点）'
  switch (mode) {
    case 'smart':
      return style === 'short' ? `国内直连 · 其他走 ${exit}` : `国内网站直连，其他走 ${exit}`
    case 'proxy-all':
      return `全部走 ${exit}`
    case 'only-sites':
      return `${packs.length ? packLabels(packs) : '指定网站'} 走 ${exit}，其他直连`
    case 'direct-all':
      return '全部直连'
    default:
      return style === 'short' ? `按规则分流 · 其他走 ${exit}` : `按你的规则分流，其他走 ${exit}`
  }
}

/**
 * How a saved device goes online, the same everywhere (上网方式 card, device header, 设备 and 首页 lists).
 * `profile` = name of its 规则方案. Rules of its own: the default exit takes the rest, be it a node, 直连 or 拦截.
 */
export function deviceRouteSentence(
  d: Pick<Device, 'rules' | 'defaultOutbound'>,
  profile: string | undefined,
  labelOf: (r: OutboundRef) => string,
  packs: readonly string[] = [],
): string {
  if (profile)
    return profileRouteSentence(profile, d.defaultOutbound, labelOf)
  const mode = detectMode(d.rules, d.defaultOutbound)
  if (mode === 'custom' && d.defaultOutbound)
    return `按规则分流 · ${defaultExitText(d.defaultOutbound, labelOf)}`
  const exit = routeExit(d.rules, d.defaultOutbound)
  return routeSentence(mode, exit ? labelOf(exit) : '', packs)
}

// ---------------------------------------------------------------------------
// 接入教程: which tab to open first
// ---------------------------------------------------------------------------

export type ConnectOs = 'windows' | 'macos' | 'linux' | 'mobile' | 'browser'

/** Best first tab for the browser the user is on (they usually set up the device they are on). */
export function guessOs(ua: string): ConnectOs {
  const s = ua.toLowerCase()
  if (/iphone|ipad|ipod|android|mobile|harmonyos/.test(s))
    return 'mobile'
  if (s.includes('windows'))
    return 'windows'
  if (s.includes('mac os') || s.includes('macintosh'))
    return 'macos'
  if (/linux|x11|cros/.test(s))
    return 'linux'
  return 'browser'
}

// ---------------------------------------------------------------------------
// 检测连接 checklist (3 rows mapped from the existing check result)
// ---------------------------------------------------------------------------

export type CheckRowKey = 'server' | 'device' | 'internet'
export type CheckRowState = 'ok' | 'bad' | 'idle'

export interface CheckRow {
  key: CheckRowKey
  label: string
  state: CheckRowState
  /** one sentence explaining a failed row */
  detail?: string
  /** one fix for a failed row */
  action?: SuggestionAction
}

export interface CheckRowsInput {
  result?: Pick<DeviceCheckResult, 'ok' | 'error' | 'exitIp' | 'location' | 'mode'> | null
  /** request-level failure (409 / 503 / network) */
  failure?: { status: number, message: string } | null
  /** suggestions for the failure (checkSuggestions / gatewayCheckSuggestions / checkErrorSuggestions) */
  suggestions?: readonly Suggestion[]
  gateway?: boolean
  /** shown on the internet row when ok: 「出口 1.2.3.4 · 美国」 / 「走 美国-01」 */
  exitText?: string
}

const ROW_LABELS: Record<CheckRowKey, string> = {
  server: '服务器在运行',
  device: '设备连得上',
  internet: '能访问外网',
}

/** 服务器在运行 / 设备连得上 / 能访问外网: the first failing row gets one sentence and one fix. */
export function checkRows(i: CheckRowsInput): CheckRow[] {
  const rows: CheckRow[] = (['server', 'device', 'internet'] as const).map(key => ({ key, label: ROW_LABELS[key], state: 'idle' }))
  const sg = i.suggestions ?? []
  const first = sg[0]
  const fix = sg.find(s => s.action !== 'none')?.action
  const fail = (idx: number, detail: string) => {
    for (let k = 0; k < idx; k++)
      rows[k]!.state = 'ok'
    rows[idx] = { ...rows[idx]!, state: 'bad', detail: first?.text ?? detail, ...(fix ? { action: fix } : {}) }
  }
  if (i.failure) {
    if (i.failure.status === 409)
      fail(1, i.failure.message || '设备已停用')
    else fail(0, i.failure.message || '检测请求失败')
    return rows
  }
  const r = i.result
  if (!r)
    return rows
  const gw = r.mode === 'gateway' || (!!i.gateway && !r.mode)
  if (r.ok) {
    for (const row of rows)
      row.state = 'ok'
    if (i.exitText)
      rows[2]!.label = `${ROW_LABELS.internet}（${i.exitText}）`
    return rows
  }
  const err = r.error || ''
  if (gw) {
    if (/未开启|未生效/.test(err))
      fail(0, err)
    else fail(1, err || '还没收到这台设备的流量')
    return rows
  }
  if (/未运行|没有监听/.test(err))
    fail(0, err)
  else if (/407|认证/.test(err))
    fail(1, err)
  else fail(2, err || '连接失败')
  return rows
}

/** 首页 getting-started card: full card, 稍后再说 strip, 全部就绪 line, or gone (ActionTiles). */
export type GettingStartedState = 'full' | 'strip' | 'done' | 'hidden'
