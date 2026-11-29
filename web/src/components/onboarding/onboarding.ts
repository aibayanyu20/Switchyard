// Pure helpers for the guided UI (quick-start checklist, add-device wizard,
// connection check). No Vue, no API calls: unit-tested with node:test.

import type { ApiError } from '../../api/http.ts'
import type { AccessMethod, DeviceCheckResult, DeviceInput, Node, OutboundRef, Rule, ServerAddress } from '../../api/types.ts'
import type { ModeKey } from '../../utils/presets.ts'
import { buildMode, MODES } from '../../utils/presets.ts'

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
// Quick-start checklist
// ---------------------------------------------------------------------------

export type StepKey = 'host' | 'gateway' | 'node' | 'device' | 'check'

/** How the user connects devices: proxy account (SOCKS5/HTTP) or 旁路由 (gateway + DNS). */
export type OnboardingMode = 'proxy' | 'gateway'

export interface ChecklistInput {
  /** v0.5; default 'proxy' */
  mode?: OnboardingMode
  /** v0.5 gateway mode: the running config captures LAN traffic */
  gatewayActive?: boolean
  publicHost: string
  nodes: number
  devices: number
  /** a connection check succeeded at least once (remembered locally) */
  checked: boolean
  /** the user chose to continue without nodes */
  skipNodes: boolean
}

export interface StepState {
  key: StepKey
  done: boolean
  /** done because the user skipped it */
  skipped: boolean
}

export function checklistSteps(i: ChecklistInput): StepState[] {
  const first: StepState = i.mode === 'gateway'
    ? { key: 'gateway', done: !!i.gatewayActive, skipped: false }
    : { key: 'host', done: !!i.publicHost.trim(), skipped: false }
  return [
    first,
    { key: 'node', done: i.nodes > 0 || i.skipNodes, skipped: i.nodes === 0 && i.skipNodes },
    { key: 'device', done: i.devices > 0, skipped: false },
    { key: 'check', done: i.checked && i.devices > 0, skipped: false },
  ]
}

/** Index of the first unfinished step, or -1 when all are done. */
export function currentStep(steps: readonly StepState[]): number {
  return steps.findIndex(s => !s.done)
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

/** Default node for the wizard: the fastest working node, else the first usable one. */
export function defaultNode(nodes: readonly Node[]): Node | undefined {
  return sortNodesForPick(nodes)[0]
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
  overview: { text: '代理程序 sing-box 没在运行：到总览页查看状态和最近错误，点“重新应用”试试。', action: 'overview' },
  auth: { text: '代理认证失败：如果刚重置过密码或刚改过设备，请等几秒让配置生效后再检测；仍失败就到总览页点“重新应用”。', action: 'overview' },
  checkUrl: { text: '代理本身是通的，是“出口检测地址”不合适：到设置里把它改回 https://www.cloudflare.com/cdn-cgi/trace。', action: 'settings' },
  block: { text: '检测网站被你的规则或默认出口设成了“拦截”。把默认出口改成直连或某个节点再试。', action: 'rules' },
  swapNode: { text: '当前节点可能已失效：在“默认出口”里换一个节点再检测。', action: 'none' },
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
    return { message: err.message || '设备已停用', suggestions: [{ text: '这台设备已停用，先在页面顶部把它启用再检测。', action: 'enable' }] }
  if (err.status === 503) {
    return {
      message: 'sing-box 没有在运行，代理暂时不可用',
      suggestions: [{ text: '到总览页查看 sing-box 状态和最近错误，点“重新应用”试试。', action: 'overview' }],
    }
  }
  return { message: err.message || '检测请求失败', suggestions: [{ text: '检查管理后台与服务器的连接后重试。', action: 'none' }] }
}
