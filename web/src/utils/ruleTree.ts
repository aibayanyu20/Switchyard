// v0.9 rule conditions: the single UI catalog of match conditions (COND_META) and the
// conversion between a stored RuleMatch and the visual builder's tree of condition rows.
// Pure (no Vue / API imports): unit-tested with node:test.
//
// sing-box semantics of a flat (default) rule, which the builder's boxes mirror:
//   (domain* | ipCidr | ipIsPrivate | geosite | geoip | ruleSet: any one)
//   AND (port | portRange: any one)
//   AND (sourceIpCidr | sourceIpIsPrivate: any one) AND (sourcePort | sourcePortRange: any one)
//   AND every other field (network, ipVersion, protocol, client).
// Values inside one condition row are always "any one of".

import type { LogicalMatch, RuleMatch, SniffClient, SniffProtocol, UserRuleSet } from '../api/types.ts'
import { parseIPv4, parseIPv6 } from './smartInput.ts'

export type CondType = 'domainSuffix' | 'domain' | 'domainKeyword' | 'domainRegex' | 'geosite' | 'geoip' | 'ipCidr' | 'ipIsPrivate' | 'ruleSet'
  | 'port' | 'portRange' | 'sourceIpCidr' | 'sourceIpIsPrivate' | 'sourcePort' | 'sourcePortRange' | 'network' | 'ipVersion' | 'protocol' | 'client'

export type CondBox = 'target' | 'port' | 'source' | 'other'
export type CondInputKind = 'tags' | 'switch' | 'select' | 'segmented' | 'geo' | 'ruleset'
/** how the values are stored in RuleMatch */
type ValueKind = 'strings' | 'ints' | 'bool' | 'string' | 'int'
export type UncertainCat = 'geo' | 'source' | 'sniff' | 'remote-set'

export interface CondOption { label: string, value: string }

export interface CondRow {
  id: string
  type: CondType
  /** bool types: ['true']; single-value types: [value] */
  values: string[]
}

export interface CondGroup {
  id: string
  mode: 'and' | 'or'
  invert: boolean
  rows: CondRow[]
  /** non-empty = 组合条件 (logical rule); rows, when also present, form one more child */
  groups: CondGroup[]
}

export interface CondMeta {
  label: string
  /** short chip label */
  short: string
  box: CondBox
  input: CondInputKind
  value: ValueKind
  options?: readonly CondOption[]
  placeholder: string
  example: string
  help: string
  /** returns a full problem sentence, or null when the value is fine */
  validate: (v: string) => string | null
  /** turns a typed / pasted value into the stored form (domains: drop scheme, path, "*.") */
  normalize?: (v: string) => string
  /**
   * false = values may contain commas / spaces (regexes): the tag input only splits pasted
   * text on newlines and never re-splits values that are already stored
   */
  split?: false
  /** allowed in inline rule sets (sing-box headless rules) */
  headless: boolean
  /** the rule tester cannot decide this offline */
  uncertainInTester?: UncertainCat
  /** phrase for the plain-Chinese sentence, e.g. "访问 openai.com 及子域名" */
  describe: (values: string[]) => string
}

export const SNIFF_NOTE = '需要先识别流量，每条新连接最多多等 0.3 秒'

export const PROTOCOL_OPTIONS: readonly CondOption[] = [
  { value: 'tls', label: 'HTTPS/TLS' },
  { value: 'http', label: 'HTTP' },
  { value: 'quic', label: 'QUIC/HTTP3' },
  { value: 'dns', label: 'DNS' },
  { value: 'stun', label: 'STUN（视频通话）' },
  { value: 'bittorrent', label: 'BT 下载' },
  { value: 'dtls', label: 'DTLS' },
  { value: 'ssh', label: 'SSH' },
  { value: 'rdp', label: '远程桌面' },
  { value: 'ntp', label: '时间同步' },
] satisfies Array<{ value: SniffProtocol, label: string }>

export const CLIENT_OPTIONS: readonly CondOption[] = [
  { value: 'chromium', label: 'Chrome / Edge 等（chromium）' },
  { value: 'safari', label: 'Safari' },
  { value: 'firefox', label: 'Firefox' },
  { value: 'quic-go', label: 'quic-go' },
] satisfies Array<{ value: SniffClient, label: string }>

export const NETWORK_OPTIONS: readonly CondOption[] = [
  { value: 'tcp', label: 'TCP' },
  { value: 'udp', label: 'UDP' },
  { value: 'icmp', label: 'ICMP（仅旁路由）' },
]

export const IP_VERSION_OPTIONS: readonly CondOption[] = [
  { value: '4', label: 'IPv4' },
  { value: '6', label: 'IPv6' },
]

const GEO_NAME_RE = /^[a-z0-9!@._-]+$/
const PORT_RANGE_RE = /^(?:\d{1,5}:\d{1,5}|:\d{1,5}|\d{1,5}:)$/
export const RULE_SET_NAME_RE = /^[a-z0-9][a-z0-9_-]{0,31}$/

/** "https://www.OpenAI.com:443/chat" → "www.openai.com"; "*.google.com" → "google.com" (suffix) */
function hostOf(v: string): string {
  let s = v.trim().toLowerCase()
  s = s.replace(/^[a-z][a-z0-9+.-]*:\/\//, '')
  s = s.replace(/[/?#].*$/, '')
  if (!s.startsWith('['))
    s = s.replace(/:\d+$/, '')
  return s.replace(/\.$/, '')
}

function domainProblem(label: string, v: string): string | null {
  if (!v.trim())
    return `${label}不能为空`
  if (/[\s/:]/.test(v))
    return `${label} “${v}” 无效：只写域名，例如 openai.com`
  if (v.length > 253)
    return `${label} “${v}” 太长`
  return null
}

function cidrProblem(label: string, v: string): string | null {
  const [ip = '', bits, extra] = v.split('/')
  if (extra !== undefined)
    return `${label} “${v}” 无效`
  const v4 = parseIPv4(ip)
  const v6 = v4 ? null : parseIPv6(ip)
  if (!v4 && !v6)
    return `${label} “${v}” 无效，例如 1.1.1.1 或 10.0.0.0/8`
  if (bits !== undefined) {
    const n = Number(bits)
    if (!/^\d{1,3}$/.test(bits) || n > (v4 ? 32 : 128))
      return `${label} “${v}” 的掩码位数无效`
  }
  return null
}

function portProblem(label: string, v: string): string | null {
  const n = Number(v)
  if (!/^\d+$/.test(v) || n < 1 || n > 65535)
    return `${label} “${v}” 无效，应为 1–65535`
  return null
}

function portRangeProblem(label: string, v: string): string | null {
  if (!PORT_RANGE_RE.test(v))
    return `${label} “${v}” 无效，格式为 a:b、:b 或 a:`
  const [a, b] = v.split(':').map(x => (x === '' ? null : Number(x)))
  if ((a !== null && a !== undefined && (a < 1 || a > 65535)) || (b !== null && b !== undefined && (b < 1 || b > 65535)))
    return `${label} “${v}” 无效，端口应为 1–65535`
  if (a !== null && a !== undefined && b !== null && b !== undefined && a > b)
    return `${label} “${v}” 无效：前面的端口要小于后面的`
  return null
}

function optionLabel(opts: readonly CondOption[], v: string): string {
  return opts.find(o => o.value === v)?.label ?? v
}

function list(values: string[], max = 3): string {
  if (values.length <= max)
    return values.join('、')
  return `${values.slice(0, max).join('、')} 等 ${values.length} 个`
}

function portRangeText(r: string): string {
  const [a, b] = r.split(':')
  if (!a)
    return `${b} 及以下`
  if (!b)
    return `${a} 及以上`
  return `${a}–${b}`
}

/** Friendly geosite / geoip names (kept here so ruleTree stays importable from rules.ts). */
export const GEOSITE_LABELS: Readonly<Record<string, string>> = {
  'cn': '国内网站',
  'geolocation-cn': '国内网站',
  'geolocation-!cn': '国外网站',
  'category-ads-all': '广告',
  'category-ads': '广告',
  'private': '内网域名',
  'google': 'Google',
  'github': 'GitHub',
  'netflix': 'Netflix',
  'youtube': 'YouTube',
  'telegram': 'Telegram',
  'disney': 'Disney+',
  'spotify': 'Spotify',
  'hbo': 'HBO',
  'openai': 'OpenAI',
  'anthropic': 'Anthropic',
  'twitter': 'Twitter / X',
  'facebook': 'Facebook',
  'instagram': 'Instagram',
  'tiktok': 'TikTok',
  'apple': 'Apple',
  'microsoft': 'Microsoft',
  'steam': 'Steam',
  'bilibili': '哔哩哔哩',
  'category-games': '游戏',
}

export const GEOIP_LABELS: Readonly<Record<string, string>> = {
  cn: '国内 IP',
  private: '内网 IP',
  telegram: 'Telegram IP',
  us: '美国 IP',
  hk: '香港 IP',
  tw: '台湾 IP',
  jp: '日本 IP',
  sg: '新加坡 IP',
  kr: '韩国 IP',
}

/**
 * Best-effort RE2 check in the browser: rejects what Go RE2 never accepts (look-around,
 * back-references, atomic groups) and plain syntax errors (unbalanced brackets…). RE2-only
 * syntax ((?i), (?P<n>…), (?s:…)) is rewritten to its JS equivalent before compiling.
 */
export function re2Problem(v: string): string | null {
  if (/\(\?<?[=!]|\(\?>/.test(v))
    return `正则 “${v}” 无效：Go RE2 不支持 (?=…)、(?!…)、(?<=…) 等前后瞻`
  if (/(^|[^\\])(\\\\)*\\[1-9]/.test(v))
    return `正则 “${v}” 无效：Go RE2 不支持 \\1 这样的反向引用`
  const js = v
    .replace(/\(\?P</g, '(?<')
    .replace(/\(\?[imsU-]+\)/g, '')
    .replace(/\(\?[imsU-]+:/g, '(?:')
  try {
    // eslint-disable-next-line no-new
    new RegExp(js)
  }
  catch {
    return `正则 “${v}” 无效：请检查括号、方括号是否成对`
  }
  return null
}

const geositeLabel = (v: string) => GEOSITE_LABELS[v] ?? `${v} 类网站`
const geoipLabel = (v: string) => GEOIP_LABELS[v] ?? `${v.toUpperCase()} 地区 IP`

export const COND_META: Readonly<Record<CondType, CondMeta>> = {
  domainSuffix: {
    label: '网站及其子域名',
    short: '网站',
    box: 'target',
    input: 'tags',
    value: 'strings',
    placeholder: 'openai.com',
    example: '例：openai.com（也匹配 chat.openai.com）',
    help: '最常用：写主域名就行，所有子域名一起匹配',
    validate: v => domainProblem('域名', v),
    normalize: v => hostOf(v).replace(/^\*\./, ''),
    headless: true,
    describe: vs => `访问 ${list(vs)} 及子域名`,
  },
  domain: {
    label: '完整域名',
    short: '精确域名',
    box: 'target',
    input: 'tags',
    value: 'strings',
    placeholder: 'www.example.com',
    example: '例：www.example.com（只匹配这一个）',
    help: '只匹配完全相同的域名，不含子域名',
    validate: v => domainProblem('域名', v),
    normalize: hostOf,
    headless: true,
    describe: vs => `访问 ${list(vs)}`,
  },
  domainKeyword: {
    label: '域名包含',
    short: '关键词',
    box: 'target',
    input: 'tags',
    value: 'strings',
    placeholder: 'google',
    example: '例：google',
    help: '域名里含有这个词就算，范围较大，请谨慎使用',
    validate: v => (v.trim() ? (/\s/.test(v) ? `关键词 “${v}” 不能包含空格` : null) : '关键词不能为空'),
    normalize: v => v.trim().toLowerCase(),
    headless: true,
    describe: vs => `访问域名含“${list(vs)}”的网站`,
  },
  domainRegex: {
    label: '域名正则（高级）',
    short: '正则',
    box: 'target',
    input: 'tags',
    value: 'strings',
    placeholder: '^stun\\..+',
    example: '例：^stun\\..+',
    help: 'Go 正则语法（RE2）：不支持 (?=…)、(?!…) 等前后瞻和 \\1 反向引用',
    // JS RegExp and Go RE2 disagree (e.g. (?i)): catch the clear errors here, the server stays the authority
    validate: v => (v.trim() ? re2Problem(v) : '正则不能为空'),
    // {1,3} and literal spaces are valid regex: never split on , or space
    split: false,
    headless: true,
    describe: vs => `访问符合 ${list(vs, 2)} 的域名`,
  },
  geosite: {
    label: '网站分类',
    short: 'geosite',
    box: 'target',
    input: 'geo',
    value: 'strings',
    placeholder: 'netflix、cn',
    example: '例：netflix、cn（中国网站）',
    help: '社区维护的网站分类（geosite），会自动下载',
    validate: v => (GEO_NAME_RE.test(v) ? null : `geosite 名称 “${v}” 无效，只能包含小写字母、数字和 !@._-`),
    normalize: v => v.trim().toLowerCase().replace(/^geosite:/, ''),
    headless: false,
    uncertainInTester: 'geo',
    // 访问 Netflix / 访问国内网站 (a space only before Latin names)
    describe: (vs) => {
      const names = list(vs.map(geositeLabel))
      return `访问${/^[\w(]/.test(names) ? ' ' : ''}${names}`
    },
  },
  geoip: {
    label: 'IP 所在国家/地区',
    short: 'geoip',
    box: 'target',
    input: 'geo',
    value: 'strings',
    placeholder: 'cn',
    example: '例：cn',
    help: '按 IP 归属地匹配（geoip），只在访问的是 IP 地址时判断',
    validate: v => (GEO_NAME_RE.test(v) ? null : `geoip 名称 “${v}” 无效，只能包含小写字母、数字和 !@._-`),
    normalize: v => v.trim().toLowerCase().replace(/^geoip:/, ''),
    headless: false,
    uncertainInTester: 'geo',
    describe: vs => `访问${list(vs.map(geoipLabel))}`,
  },
  ipCidr: {
    label: '目标 IP / 网段',
    short: 'IP段',
    box: 'target',
    input: 'tags',
    value: 'strings',
    placeholder: '1.1.1.1、10.0.0.0/8',
    example: '例：1.1.1.1、10.0.0.0/8',
    help: '只在访问的是 IP 地址时判断（服务端不做 DNS 解析）',
    validate: v => cidrProblem('IP 段', v),
    normalize: v => v.trim().toLowerCase(),
    headless: true,
    describe: vs => `访问 ${list(vs.map(c => c.replace(/\/(32|128)$/, '')))}`,
  },
  ipIsPrivate: {
    label: '目标是局域网/内网地址',
    short: '内网地址',
    box: 'target',
    input: 'switch',
    value: 'bool',
    placeholder: '',
    example: '192.168.x.x、10.x.x.x 等都算',
    help: '访问的是局域网 IP（不含域名）时命中',
    validate: () => null,
    headless: false,
    describe: () => '访问内网地址',
  },
  ruleSet: {
    label: '规则集',
    short: '规则集',
    box: 'target',
    input: 'ruleset',
    value: 'strings',
    placeholder: '选择规则集',
    example: 'AI 服务、流媒体、国内网站，或自己建的规则集',
    help: '一条规则引用规则集时，不能再写其他「访问的目标」、端口或来源条件（请放到另一条规则或「组合条件」里）',
    validate: v => (RULE_SET_NAME_RE.test(v) ? null : `规则集名称 “${v}” 无效`),
    headless: false,
    uncertainInTester: 'remote-set',
    describe: vs => `访问规则集 ${list(vs)} 里的目标`,
  },
  port: {
    label: '目标端口',
    short: '端口',
    box: 'port',
    input: 'tags',
    value: 'ints',
    placeholder: '443',
    example: '例：443',
    help: '网站一般是 443（HTTPS）或 80（HTTP）',
    validate: v => portProblem('端口', v),
    normalize: v => v.trim(),
    headless: true,
    describe: vs => `端口是 ${list(vs, 4)}`,
  },
  portRange: {
    label: '目标端口范围',
    short: '端口范围',
    box: 'port',
    input: 'tags',
    value: 'strings',
    placeholder: '8000:9000',
    example: '例：8000:9000',
    help: '格式 a:b；:b 表示 b 及以下，a: 表示 a 及以上',
    validate: v => portRangeProblem('端口范围', v),
    normalize: v => v.trim().replace(/\s*[-~～]\s*/, ':'),
    headless: true,
    describe: vs => `端口在 ${list(vs.map(portRangeText))}`,
  },
  sourceIpCidr: {
    label: '来源设备 IP',
    short: '来源IP',
    box: 'source',
    input: 'tags',
    value: 'strings',
    placeholder: '192.168.1.50',
    example: '例：192.168.1.50、192.168.1.0/24',
    help: '发起连接的设备地址，通常用于旁路由模式',
    validate: v => cidrProblem('来源 IP', v),
    normalize: v => v.trim().toLowerCase(),
    headless: true,
    uncertainInTester: 'source',
    describe: vs => `来源是 ${list(vs.map(c => c.replace(/\/(32|128)$/, '')))}`,
  },
  sourceIpIsPrivate: {
    label: '来源是局域网设备',
    short: '来源内网',
    box: 'source',
    input: 'switch',
    value: 'bool',
    placeholder: '',
    example: '发起连接的设备在局域网里',
    help: '来源 IP 是局域网地址时命中',
    validate: () => null,
    headless: false,
    uncertainInTester: 'source',
    describe: () => '来源是局域网设备',
  },
  sourcePort: {
    label: '来源端口',
    short: '来源端口',
    box: 'source',
    input: 'tags',
    value: 'ints',
    placeholder: '5000',
    example: '例：5000',
    help: '很少用到：发起连接的一方使用的端口',
    validate: v => portProblem('来源端口', v),
    normalize: v => v.trim(),
    headless: true,
    uncertainInTester: 'source',
    describe: vs => `来源端口是 ${list(vs, 4)}`,
  },
  sourcePortRange: {
    label: '来源端口范围',
    short: '来源端口范围',
    box: 'source',
    input: 'tags',
    value: 'strings',
    placeholder: '10000:20000',
    example: '例：10000:20000',
    help: '格式 a:b；:b 表示 b 及以下，a: 表示 a 及以上',
    validate: v => portRangeProblem('来源端口范围', v),
    normalize: v => v.trim().replace(/\s*[-~～]\s*/, ':'),
    headless: true,
    uncertainInTester: 'source',
    describe: vs => `来源端口在 ${list(vs.map(portRangeText))}`,
  },
  network: {
    label: '传输协议',
    short: '协议',
    box: 'other',
    input: 'segmented',
    value: 'string',
    options: NETWORK_OPTIONS,
    placeholder: '',
    example: 'TCP：网页、App 大多数连接；UDP：视频通话、游戏、QUIC',
    help: 'ICMP（ping）只在旁路由模式下能分流',
    validate: v => (['tcp', 'udp', 'icmp'].includes(v) ? null : `network 只能是 ""、"tcp"、"udp" 或 "icmp"`),
    headless: true,
    describe: vs => `${(vs[0] ?? '').toUpperCase()} 连接`,
  },
  ipVersion: {
    label: 'IP 版本',
    short: 'IP版本',
    box: 'other',
    input: 'segmented',
    value: 'int',
    options: IP_VERSION_OPTIONS,
    placeholder: '',
    example: '访问的是 IPv4 还是 IPv6 地址',
    help: '目标是域名时服务端不解析，所以只对 IP 目标有效',
    validate: v => (v === '4' || v === '6' ? null : `IP 版本 “${v}” 无效（4 或 6）`),
    headless: false,
    describe: vs => `使用 IPv${vs[0] ?? ''}`,
  },
  protocol: {
    label: '流量类型（自动识别）',
    short: '流量类型',
    box: 'other',
    input: 'select',
    value: 'strings',
    options: PROTOCOL_OPTIONS,
    placeholder: '选择流量类型',
    example: '例：BT 下载直连，DNS 走代理',
    help: SNIFF_NOTE,
    validate: v => (PROTOCOL_OPTIONS.some(o => o.value === v) ? null : `流量类型 “${v}” 无效`),
    headless: false,
    uncertainInTester: 'sniff',
    describe: vs => `流量是 ${list(vs.map(v => optionLabel(PROTOCOL_OPTIONS, v)))}`,
  },
  client: {
    label: '浏览器类型（仅 QUIC）',
    short: '浏览器',
    box: 'other',
    input: 'select',
    value: 'strings',
    options: CLIENT_OPTIONS,
    placeholder: '选择浏览器类型',
    example: '按 QUIC 连接识别出的浏览器',
    help: SNIFF_NOTE,
    validate: v => (CLIENT_OPTIONS.some(o => o.value === v) ? null : `浏览器类型 “${v}” 无效（chromium、safari、firefox 或 quic-go）`),
    headless: false,
    uncertainInTester: 'sniff',
    describe: vs => `浏览器是 ${list(vs.map(v => optionLabel(CLIENT_OPTIONS, v).replace(/（.*）/, '')))}`,
  },
}

export const COND_TYPES = Object.keys(COND_META) as CondType[]

export const BOX_META: Readonly<Record<CondBox, { title: string, hint: string }>> = {
  target: { title: '访问的目标', hint: '满足任意一个即可' },
  port: { title: '目标端口', hint: '满足任意一个即可' },
  source: { title: '来源', hint: '来源 IP 任选其一；同时写了来源端口时两者都要满足' },
  other: { title: '其它', hint: '每一项都要满足' },
}
export const BOXES: readonly CondBox[] = ['target', 'port', 'source', 'other']

export function typesInBox(box: CondBox, headless = false): CondType[] {
  return COND_TYPES.filter(t => COND_META[t].box === box && (!headless || COND_META[t].headless))
}

/** Every RuleMatch key the web understands (JSON mode, schema). */
export const MATCH_KEYS: readonly string[] = [...COND_TYPES, 'invert', 'logical']

const CLIENT_ONLY_PREFIXES = ['process', 'package', 'wifi', 'sourcemac', 'sourcehostname']
const CLIENT_ONLY_KEYS = new Set(['user', 'userid', 'networktype', 'networkisexpensive', 'networkisconstrained', 'clashmode', 'preferredby'])

export const MSG_CLIENT_ONLY = '进程名、应用包名、系统用户、WiFi、网络类型等条件只有在设备本机运行 sing-box 时才能判断，Switchyard 在路由器/服务器上统一分流，看不到这些信息，因此不支持'
export const MSG_RULE_SET_MIXED = '规则集请单独写一条规则，或放进「组合条件」里'
export const MSG_ICMP_PROXY = 'ICMP（ping）只在旁路由模式下能分流'
/** separators the tag input splits typed / pasted text on */
export const TAG_SEPARATORS: readonly string[] = [',', '，', ' ', '\n', '\t', ';', '；', '、']

export function tagSeparatorsOf(meta: CondMeta): readonly string[] {
  return meta.split === false ? ['\n'] : TAG_SEPARATORS
}

/** tag input value → stored values: split pasted text, normalise, drop empties and duplicates */
export function tagValuesOf(meta: CondMeta, v: unknown): string[] {
  const re = meta.split === false ? /\r?\n+/ : /[\s,，;；、]+/
  const raw = (Array.isArray(v) ? v : []).flatMap(x => String(x).split(re))
  const out: string[] = []
  for (const x of raw) {
    const s = meta.normalize ? meta.normalize(x) : x.trim()
    if (s && !out.includes(s))
      out.push(s)
  }
  return out
}

export const MAX_LOGICAL_DEPTH = 3
export const MAX_CHILDREN = 16
export const MAX_LEAVES = 64

/** Same rule as the server (process*, package*, wifi*, user, networkType, clashMode …). */
export function isClientOnlyKey(k: string): boolean {
  const l = k.toLowerCase().replace(/_/g, '')
  return CLIENT_ONLY_PREFIXES.some(p => l.startsWith(p)) || CLIENT_ONLY_KEYS.has(l)
}

// ---------------------------------------------------------------------------
// Tree <-> RuleMatch
// ---------------------------------------------------------------------------

let seq = 0
const nid = (p: string) => `${p}${++seq}`

export function newRow(type: CondType, values: string[] = []): CondRow {
  const meta = COND_META[type]
  const init = values.length ? values : meta.value === 'bool' ? ['true'] : meta.input === 'segmented' ? [meta.options![0]!.value] : []
  return { id: nid('r'), type, values: [...init] }
}

export function newGroup(rows: CondRow[] = [], mode: 'and' | 'or' = 'and'): CondGroup {
  return { id: nid('g'), mode, invert: false, rows, groups: [] }
}

function rowsOf(m: RuleMatch): CondRow[] {
  const rows: CondRow[] = []
  const rec = m as Record<string, unknown>
  for (const t of COND_TYPES) {
    const meta = COND_META[t]
    const v = rec[t]
    switch (meta.value) {
      case 'bool':
        if (v === true)
          rows.push(newRow(t, ['true']))
        break
      case 'string':
        if (typeof v === 'string' && v)
          rows.push(newRow(t, [v]))
        break
      case 'int':
        if (typeof v === 'number' && v)
          rows.push(newRow(t, [String(v)]))
        break
      default:
        if (Array.isArray(v) && v.length)
          rows.push(newRow(t, v.map(String)))
    }
  }
  return rows
}

/** Stored match → editable tree. A flat match becomes one group of rows. */
export function matchToTree(m: RuleMatch | null | undefined): CondGroup {
  const g = newGroup()
  if (!m)
    return g
  g.invert = !!m.invert
  if (m.logical) {
    g.mode = m.logical.mode === 'or' ? 'or' : 'and'
    g.groups = (m.logical.rules ?? []).map(c => matchToTree(c))
    return g
  }
  g.rows = rowsOf(m)
  return g
}

export interface TreeOptions {
  /** inline rule sets: only COND_META.headless types */
  headless?: boolean
  /** known Settings.ruleSets names (undefined = do not check) */
  ruleSets?: readonly string[]
}

export interface TreeResult {
  match?: RuleMatch
  problems: string[]
}

/**
 * Conditions that cannot sit next to ruleSet in the same flat match (server validateMatch:
 * sing-box merges a set's address / port / source groups into the outer rule's groups).
 */
export const RULE_SET_EXCLUSIVE: readonly CondType[] = ['domain', 'domainSuffix', 'domainKeyword', 'domainRegex', 'ipCidr', 'ipIsPrivate', 'geosite', 'geoip', 'port', 'portRange', 'sourceIpCidr', 'sourcePort', 'sourcePortRange', 'sourceIpIsPrivate']

/** Rows of one group → a flat RuleMatch (same-type rows merge, values deduplicated). */
function leafMatch(rows: readonly CondRow[], problems: string[], opts: TreeOptions): RuleMatch {
  const m: Record<string, unknown> = {}
  for (const row of rows) {
    const meta = COND_META[row.type]
    if (!meta)
      continue
    const values = [...new Set(row.values.map(v => String(v).trim()).filter(Boolean))]
    if (!values.length)
      continue
    if (opts.headless && !meta.headless) {
      problems.push(`规则集里不能使用「${meta.label}」`)
      continue
    }
    switch (meta.value) {
      case 'bool':
        if (values[0] === 'true')
          m[row.type] = true
        continue
      case 'string':
      case 'int': {
        const v = values[values.length - 1]!
        const p = meta.validate(v)
        if (p) {
          problems.push(p)
          continue
        }
        if (opts.headless && row.type === 'network' && v === 'icmp') {
          problems.push('规则集里的传输协议只能是 TCP 或 UDP')
          continue
        }
        m[row.type] = meta.value === 'int' ? Number(v) : v
        continue
      }
    }
    const ok: Array<string | number> = []
    for (const v of values) {
      const p = meta.validate(v)
      if (p) {
        problems.push(p)
        continue
      }
      if (row.type === 'ruleSet' && opts.ruleSets && !opts.ruleSets.includes(v)) {
        problems.push(`规则集「${v}」不存在`)
        continue
      }
      ok.push(meta.value === 'ints' ? Number(v) : v)
    }
    if (!ok.length)
      continue
    const prev = (m[row.type] as Array<string | number> | undefined) ?? []
    m[row.type] = [...new Set([...prev, ...ok])]
  }
  if (m.ruleSet && RULE_SET_EXCLUSIVE.some(t => m[t] !== undefined))
    problems.push(MSG_RULE_SET_MIXED)
  return m as RuleMatch
}

function countLeaves(m: RuleMatch): number {
  return m.logical ? m.logical.rules.reduce((n, c) => n + countLeaves(c), 0) : 1
}

/** true when the match has at least one condition (invert alone does not count). */
export function matchHasCondition(m: RuleMatch | null | undefined): boolean {
  if (!m)
    return false
  if (m.logical)
    return true
  const rec = m as Record<string, unknown>
  return COND_TYPES.some((t) => {
    const v = rec[t]
    return Array.isArray(v) ? v.length > 0 : !!v
  })
}

/**
 * Editable tree → RuleMatch. Simple trees (no groups) give a FLAT match; a combination with a
 * single non-inverted child reduces to that child. Problems use plain Chinese.
 */
export function treeToMatch(g: CondGroup, opts: TreeOptions = {}): TreeResult {
  const problems: string[] = []
  const match = groupMatch(g, 1, problems, opts, null)
  if (match && countLeaves(match) > MAX_LEAVES)
    problems.push(`条件太多：最多 ${MAX_LEAVES} 组`)
  return problems.length || !match ? { problems: problems.length ? problems : ['至少填写一个匹配条件'] } : { match, problems }
}

/** an inline rule set holds 1..MAX_INLINE_RULES rules (server maxInlineRules) */
export const MAX_INLINE_RULES = 256

/**
 * Rule-set tree → its rules. A root 或者 combination is the list of rules itself, so each
 * child is validated on its own (depth / 16-children / 64-leaf limits apply per rule, as on
 * the server) instead of as one big logical rule.
 */
export function treeToInlineRules(t: CondGroup): { rules: RuleMatch[], problems: string[] } {
  let parts: CondGroup[] = [t]
  if (t.mode === 'or' && !t.invert && t.groups.length) {
    parts = t.rows.some(r => r.values.some(v => String(v).trim()))
      ? [{ ...newGroup(t.rows), id: `${t.id}-rows` }, ...t.groups]
      : t.groups
  }
  const rules: RuleMatch[] = []
  const problems: string[] = []
  parts.forEach((g, i) => {
    const r = treeToMatch(g, { headless: true })
    if (!r.match) {
      problems.push(...r.problems.map(p => (parts.length > 1 ? `第 ${i + 1} 组：${p}` : p)))
      return
    }
    const m = r.match
    // a single tree (not split above) whose root is 或者 still means "any of these rules"
    if (parts.length === 1 && m.logical?.mode === 'or' && !m.invert)
      rules.push(...m.logical.rules)
    else
      rules.push(m)
  })
  if (rules.length > MAX_INLINE_RULES)
    problems.push(`自己写的规则集最多 ${MAX_INLINE_RULES} 组`)
  return problems.length ? { rules: [], problems } : { rules, problems }
}

/** "第 1 组 › 第 2 组" — the same labels the editor shows for nested groups */
export function groupPathLabel(path: readonly number[]): string {
  return path.map(i => `第 ${i + 1} 组`).join(' › ')
}

/** ids of (non-root) groups without any condition — the editor marks them after a failed save */
export function emptyGroupIds(g: CondGroup): string[] {
  const out: string[] = []
  const walk = (x: CondGroup, root: boolean) => {
    if (x.groups.length) {
      x.groups.forEach(c => walk(c, false))
      return
    }
    if (!root && !matchHasCondition(leafMatch(x.rows, [], {})))
      out.push(x.id)
  }
  walk(g, true)
  return out
}

function groupMatch(g: CondGroup, depth: number, problems: string[], opts: TreeOptions, path: number[] | null): RuleMatch | undefined {
  if (!g.groups.length) {
    const before = problems.length
    const m = leafMatch(g.rows, problems, opts)
    if (!matchHasCondition(m)) {
      // values dropped as invalid / unknown already have their own problem: an extra
      // "empty" error would only point the user at the wrong line
      if (problems.length === before)
        problems.push(path === null ? '至少填写一个匹配条件' : `组合里的${groupPathLabel(path)}没有任何条件`)
      return undefined
    }
    if (g.invert)
      m.invert = true
    return m
  }
  if (depth > MAX_LOGICAL_DEPTH) {
    problems.push(`组合条件最多嵌套 ${MAX_LOGICAL_DEPTH} 层`)
    return undefined
  }
  const children: RuleMatch[] = []
  const before = problems.length
  if (g.rows.some(r => r.values.some(v => String(v).trim()))) {
    const lm = leafMatch(g.rows, problems, opts)
    if (matchHasCondition(lm))
      children.push(lm)
  }
  g.groups.forEach((c, i) => {
    const m = groupMatch(c, depth + 1, problems, opts, [...(path ?? []), i])
    if (m)
      children.push(m)
  })
  if (problems.length > before)
    return undefined
  if (!children.length) {
    problems.push('组合条件里至少要有一个条件')
    return undefined
  }
  if (children.length > MAX_CHILDREN) {
    problems.push(`组合条件里最多 ${MAX_CHILDREN} 组`)
    return undefined
  }
  if (children.length === 1) {
    const only = children[0]!
    if (!g.invert)
      return only
    if (!only.invert)
      return { ...only, invert: true }
  }
  const m: RuleMatch = { logical: { mode: g.mode, rules: children } as LogicalMatch }
  if (g.invert)
    m.invert = true
  return m
}

/** Turns a flat group into a combination: its rows move into the first child group. */
export function enableCombination(g: CondGroup): void {
  if (g.groups.length)
    return
  g.groups = [newGroup(g.rows), newGroup()]
  g.rows = []
}

/** Back to flat when that loses nothing (at most one child, which is itself flat). Returns success. */
export function disableCombination(g: CondGroup): boolean {
  if (!g.groups.length)
    return true
  if (g.groups.length > 1 || g.groups[0]!.groups.length)
    return false
  const c = g.groups[0]!
  if (c.invert && g.invert)
    return false
  g.rows = [...g.rows, ...c.rows]
  g.invert = g.invert || c.invert
  g.groups = []
  return true
}

/** A tree from the smart input's classified items (simple → 高级编辑 hand-off). */
export function treeFromMatch(m: RuleMatch): CondGroup {
  return matchToTree(m)
}

// ---------------------------------------------------------------------------
// Predicates
// ---------------------------------------------------------------------------

function walk(m: RuleMatch, f: (leaf: RuleMatch) => void): void {
  if (m.logical) {
    for (const c of m.logical.rules ?? [])
      walk(c, f)
    return
  }
  f(m)
}

/** Conditions (types) used anywhere in the match. */
export function usedTypes(m: RuleMatch): Set<CondType> {
  const out = new Set<CondType>()
  walk(m, (leaf) => {
    for (const r of rowsOf(leaf))
      out.add(r.type)
  })
  return out
}

export function usesSniff(m: RuleMatch): boolean {
  const t = usedTypes(m)
  return t.has('protocol') || t.has('client')
}

export function ruleSetNames(m: RuleMatch): string[] {
  const out = new Set<string>()
  walk(m, leaf => (leaf.ruleSet ?? []).forEach(n => out.add(n)))
  return [...out]
}

/** Uses only the pre-v0.9 flat fields (the classic sentence / chips apply unchanged). */
export function isClassicMatch(m: RuleMatch): boolean {
  if (m.logical || m.invert)
    return false
  const classic = new Set<CondType>(['domain', 'domainSuffix', 'domainKeyword', 'domainRegex', 'geosite', 'geoip', 'ipCidr', 'port', 'portRange'])
  for (const t of usedTypes(m)) {
    if (!classic.has(t) && !(t === 'network' && m.network !== 'icmp'))
      return false
  }
  return true
}

export interface RuleWarning {
  level: 'error' | 'warning' | 'info'
  text: string
}

export interface WarnContext {
  context: 'device' | 'node' | 'global'
  /** device rules: the device is reached through 旁路由 (source IPs / MACs / gateway access) */
  gateway?: boolean
  /** device rules: the device has a proxy account */
  proxy?: boolean
}

/** Inline warnings of the builder (the server stays the authority). */
export function ruleWarnings(m: RuleMatch, ctx: WarnContext): RuleWarning[] {
  const out: RuleWarning[] = []
  let icmp = false
  walk(m, (leaf) => { icmp ||= leaf.network === 'icmp' })
  const t = usedTypes(m)
  if (icmp && ctx.context === 'device' && ctx.gateway === false)
    out.push({ level: 'error', text: MSG_ICMP_PROXY })
  else if (icmp && ctx.context !== 'device')
    out.push({ level: 'info', text: 'ICMP 条件只对旁路由设备生效，代理账号的连接不会命中' })
  const source = t.has('sourceIpCidr') || t.has('sourceIpIsPrivate') || t.has('sourcePort') || t.has('sourcePortRange')
  if (source && ctx.context === 'device' && ctx.proxy && !ctx.gateway)
    out.push({ level: 'info', text: '来源条件通常用于旁路由模式' })
  if (usesSniff(m))
    out.push({ level: 'warning', text: `流量类型 / 浏览器类型：${SNIFF_NOTE}` })
  return out
}

/** Why the rule tester may skip this rule (offline-undecidable condition categories). */
export function uncertainCategories(m: RuleMatch, sets: readonly Pick<UserRuleSet, 'name' | 'kind'>[] = []): UncertainCat[] {
  const out = new Set<UncertainCat>()
  for (const t of usedTypes(m)) {
    const c = COND_META[t].uncertainInTester
    if (c && c !== 'remote-set')
      out.add(c)
  }
  for (const n of ruleSetNames(m)) {
    const s = sets.find(x => x.name === n)
    if (!s || s.kind === 'remote')
      out.add('remote-set')
  }
  return [...out]
}

// ---------------------------------------------------------------------------
// Plain-Chinese sentence (v0.9 shapes; classic matches keep rules.ts wording)
// ---------------------------------------------------------------------------

/** "访问 openai.com 及子域名 并且 端口是 443" — no trailing 时. */
export function conditionPhrase(m: RuleMatch, setLabel: (name: string) => string = n => n): string {
  let inner: string
  if (m.logical) {
    const kids = (m.logical.rules ?? []).map(c => conditionPhrase(c, setLabel))
    const joiner = m.logical.mode === 'or' ? ' 或者 ' : ' 并且 '
    inner = kids.length === 1 ? kids[0]! : kids.map(k => (k.startsWith('不满足「') ? k : `「${k}」`)).join(joiner)
    // already a bracketed list: 不满足（「a」 或者 「b」）, not 不满足「「a」 或者 「b」」
    if (m.invert && kids.length > 1)
      return `不满足（${inner}）`
  }
  else {
    const byBox = new Map<CondBox, string[]>()
    for (const r of rowsOf(m)) {
      const meta = COND_META[r.type]
      const vs = r.type === 'ruleSet' ? r.values.map(setLabel) : r.values
      const list = byBox.get(meta.box) ?? []
      list.push(meta.describe(vs))
      byBox.set(meta.box, list)
    }
    const parts: string[] = []
    for (const b of BOXES) {
      const ps = byBox.get(b)
      if (!ps?.length)
        continue
      // target / port rows are alternatives; source / other rows mostly all apply
      parts.push(ps.join(b === 'target' || b === 'port' ? ' 或 ' : ' 并且 '))
    }
    inner = parts.length ? parts.join(' 并且 ') : '任何连接'
  }
  return m.invert ? `不满足「${inner}」` : inner
}

// ---------------------------------------------------------------------------
// JSON mode: strict decoding of a raw `match` object (mirrors the server's strict decode)
// ---------------------------------------------------------------------------

function isObj(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

/**
 * Checks the keys / value shapes of a JSON `match` (recursing into logical.rules) and returns
 * it as a RuleMatch-shaped object for matchToTree. Value checks (ports, names …) happen in
 * treeToMatch. Client-only keys (processName, wifiSsid …) get the server's explanation.
 */
export function decodeMatchJson(raw: unknown, problems: string[], depth = 0): RuleMatch | null {
  if (!isObj(raw)) {
    problems.push('缺少 match 匹配条件')
    return null
  }
  const out: Record<string, unknown> = {}
  let bad = false
  const known = new Set(MATCH_KEYS)
  for (const [k, v] of Object.entries(raw)) {
    if (!known.has(k)) {
      problems.push(isClientOnlyKey(k) ? `"${k}"：${MSG_CLIENT_ONLY}` : `不认识的匹配条件 "${k}"`)
      bad = true
      continue
    }
    if (v === null || v === undefined)
      continue
    if (k === 'invert') {
      if (typeof v !== 'boolean') {
        problems.push('invert 只能是 true 或 false')
        bad = true
      }
      else if (v) {
        out.invert = true
      }
      continue
    }
    if (k === 'logical') {
      if (!isObj(v)) {
        problems.push('logical 应为 {"mode": "and" 或 "or", "rules": [...]}')
        bad = true
        continue
      }
      if (depth + 1 > MAX_LOGICAL_DEPTH) {
        problems.push(`组合条件最多嵌套 ${MAX_LOGICAL_DEPTH} 层`)
        bad = true
        continue
      }
      for (const lk of Object.keys(v)) {
        if (lk !== 'mode' && lk !== 'rules') {
          problems.push(`logical 里不认识的字段 "${lk}"`)
          bad = true
        }
      }
      if (v.mode !== 'and' && v.mode !== 'or') {
        problems.push('组合方式只能是 并且/或者（logical.mode 为 "and" 或 "or"）')
        bad = true
      }
      if (!Array.isArray(v.rules) || !v.rules.length) {
        problems.push('组合条件里至少要有一个条件')
        bad = true
        continue
      }
      const kids: RuleMatch[] = []
      for (const c of v.rules) {
        const km = decodeMatchJson(c, problems, depth + 1)
        if (!km)
          bad = true
        else kids.push(km)
      }
      out.logical = { mode: v.mode, rules: kids }
      continue
    }
    const meta = COND_META[k as CondType]
    switch (meta.value) {
      case 'bool':
        if (typeof v !== 'boolean') {
          problems.push(`${k} 只能是 true 或 false`)
          bad = true
        }
        else if (v) {
          out[k] = true
        }
        continue
      case 'string':
        // a bad value is reported and skipped; the other conditions are still checked
        if (v !== '' && (typeof v !== 'string' || meta.validate(v)))
          problems.push(meta.validate(String(v)) ?? `${k} 无效`)
        else if (v) {
          out[k] = v
        }
        continue
      case 'int':
        if (v !== 0 && v !== 4 && v !== 6)
          problems.push(`${k} 只能是 4 或 6`)
        else if (v) {
          out[k] = v
        }
        continue
    }
    if (!Array.isArray(v) || v.some(x => typeof x !== 'string' && typeof x !== 'number')) {
      problems.push(`${k} 应为数组，例如 ${meta.value === 'ints' ? '[443]' : `["${meta.placeholder.split('、')[0] || 'openai.com'}"]`}`)
      bad = true
      continue
    }
    if (v.length)
      out[k] = v.map(String)
  }
  if (out.logical) {
    const sib = Object.keys(out).filter(k => k !== 'logical' && k !== 'invert')
    if (sib.length) {
      problems.push('使用了组合条件时，其他条件要放进组合里')
      bad = true
    }
  }
  return bad ? null : out as RuleMatch
}

/**
 * sing-box OR-group of a condition: rows in the same group are alternatives ("或"), different
 * groups must all hold ("并且").
 */
export function orGroupOf(t: CondType): string {
  const box = COND_META[t].box
  if (box === 'target' || box === 'port')
    return box
  if (t === 'sourceIpCidr' || t === 'sourceIpIsPrivate')
    return 'source-ip'
  if (t === 'sourcePort' || t === 'sourcePortRange')
    return 'source-port'
  return t
}
