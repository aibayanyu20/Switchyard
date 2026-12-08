// 智能输入: turn whatever a non-expert types or pastes ("openai.com",
// "https://github.com:8443/x", "192.168.1.0/24", "8000-9000", "geosite:netflix",
// a whole list…) into rule matchers.
// Pure functions only (no Vue, no API): unit-tested with node:test.

import type { RuleMatch } from '../api/types.ts'

export type SmartCategory =
  | 'domain'
  | 'domainSuffix'
  | 'domainKeyword'
  | 'geosite'
  | 'geoip'
  | 'ipCidr'
  | 'port'
  | 'portRange'

export interface SmartItem {
  category: SmartCategory
  value: string
  /** the token this came from */
  input: string
  /** plain-Chinese note shown under the preview chip, e.g. why "www." was dropped */
  hint?: string
}

export interface SmartError {
  input: string
  error: string
}

export interface SmartResult {
  items: SmartItem[]
  errors: SmartError[]
}

export const SMART_CATEGORY_LABEL: Record<SmartCategory, string> = {
  domain: '精确域名',
  domainSuffix: '网站',
  domainKeyword: '关键词',
  geosite: '网站分类',
  geoip: 'IP 归属地',
  ipCidr: 'IP',
  port: '端口',
  portRange: '端口范围',
}

/** Splits pasted text into tokens: spaces, newlines, commas (half/full width), semicolons, 、 */
export function splitTokens(input: string): string[] {
  return input
    // "关键词: google" → "关键词:google" so the prefix is not split off
    .replace(/(关键词|精确|keyword|geosite|geoip|full|domain|suffix)\s*[:：]\s+/gi, '$1:')
    // "8000 - 9000" / "8000 ~ 9000" → "8000-9000" so the range survives splitting
    .replace(/(?<![\w.:])(\d{1,5})\s*([-~～])\s*(\d{1,5})(?![\w.:])/g, '$1-$3')
    .split(/[\s,，;；、]+/)
    .map(stripWrappers)
    .filter(Boolean)
}

/**
 * Drops quotes/brackets around a token, but keeps a "[v6]:port" literal intact so
 * the IPv6-with-port branch can see it.
 */
function stripWrappers(raw: string): string {
  let t = raw.trim()
  t = t.replace(/^["'“”‘’`<(（【]+|["'“”‘’`>)）】]+$/g, '')
  if (/^\[[0-9a-f:.]+\]:\d+$/i.test(t))
    return t
  return t.replace(/^\[+|\]+$/g, '')
}

const NAME_RE = /^[a-z0-9!@._-]+$/
const LABEL_RE = /^[a-z0-9_](?:[a-z0-9_-]{0,61}[a-z0-9_])?$/
const TLD_RE = /^(?:[a-z]{2,63}|xn--[a-z0-9-]{1,59})$/

function isPort(n: number): boolean {
  return Number.isInteger(n) && n >= 1 && n <= 65535
}

export function parseIPv4(s: string): string | null {
  const m = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.exec(s)
  if (!m)
    return null
  const parts = m.slice(1).map(Number)
  if (parts.some(p => p > 255))
    return null
  return parts.join('.')
}

/** Validates and canonicalises an IPv6 literal (without brackets) using the URL parser. */
export function parseIPv6(s: string): string | null {
  if (!s.includes(':') || !/^[0-9a-f:.]+$/i.test(s))
    return null
  try {
    const h = new URL(`http://[${s}]/`).hostname
    return h.slice(1, -1)
  }
  catch {
    return null
  }
}

/**
 * IP or CIDR prefix for 可信反向代理, matching the server's parseTrustedProxy
 * (Go netip): no leading zeros, at most 64 chars, no zone, and /0 rejected
 * (it would trust everybody). An IPv4-mapped IPv6 prefix needs at least /96.
 */
export function isIPOrCIDR(raw: string): boolean {
  const s = raw.trim()
  if (!s || s.length > 64)
    return false
  const [ip = '', bits, ...rest] = s.split('/')
  if (rest.length)
    return false
  const v4 = /^(?:(?:0|[1-9]\d{0,2})\.){3}(?:0|[1-9]\d{0,2})$/.test(ip) && parseIPv4(ip) !== null
  const v6 = !v4 && parseIPv6(ip) !== null
  if (!v4 && !v6)
    return false
  if (bits === undefined)
    return true
  if (!/^(?:[1-9]\d{0,2})$/.test(bits))
    return false
  const n = Number(bits)
  if (v4)
    return n <= 32
  // IPv4-mapped by value (URL canonical form ::ffff:a:b), however it was typed
  const mapped = /^::ffff:[\da-f]{1,4}:[\da-f]{1,4}$/i.test(parseIPv6(ip) ?? '')
  return n <= 128 && (!mapped || n >= 97)
}

/** Domain syntax check (after punycode conversion). Requires at least two labels. */
export function isDomain(s: string): boolean {
  if (s.length > 253)
    return false
  const labels = s.split('.')
  if (labels.length < 2)
    return false
  const tld = labels[labels.length - 1]!
  return labels.every(l => LABEL_RE.test(l)) && TLD_RE.test(tld)
}

/** Converts a Unicode host (例子.中国) to punycode via the URL parser; ASCII passes through. */
export function toAsciiHost(s: string): string | null {
  // eslint-disable-next-line no-control-regex
  if (/^[\x00-\x7F]*$/.test(s))
    return s
  try {
    return new URL(`http://${s}/`).hostname
  }
  catch {
    return null
  }
}

type One = SmartItem[] | SmartError

const SLD = new Set(['co', 'com', 'net', 'org', 'gov', 'edu', 'ac', 'or', 'ne', 'go'])

/** "www.google.com" → yes; "www.co.uk" → no (would match every .co.uk site). */
function canDropWww(rest: string): boolean {
  const labels = rest.split('.')
  if (labels.length < 2)
    return false
  return !(labels.length === 2 && SLD.has(labels[0]!) && labels[1]!.length === 2)
}

function err(input: string, error: string): SmartError {
  return { input, error }
}

function portItem(input: string, n: number): SmartItem {
  return { category: 'port', value: String(n), input }
}

function classifyHost(input: string, host: string, fromUrl: boolean): One {
  const v4 = parseIPv4(host)
  if (v4)
    return [{ category: 'ipCidr', value: `${v4}/32`, input }]
  const v6 = parseIPv6(host)
  if (v6)
    return [{ category: 'ipCidr', value: `${v6}/128`, input }]
  let h = host.replace(/\.$/, '')
  let hint: string | undefined
  if (h.startsWith('*.') || h.startsWith('.')) {
    h = h.replace(/^\*?\./, '')
    hint = '已去掉开头的通配符，效果相同：包含所有子域名'
  }
  const ascii = toAsciiHost(h)
  if (!ascii || !isDomain(ascii)) {
    if (!h.includes('.') && /^[a-z0-9-]+$/.test(h))
      return err(input, `“${h}” 不是完整的域名。想匹配网址里含这个词的所有网站，请写成 关键词:${h}`)
    return err(input, `无法识别 “${input}”，请输入域名（如 openai.com）、IP、端口或网址`)
  }
  h = ascii
  if (h.startsWith('www.') && canDropWww(h.slice(4))) {
    h = h.slice(4)
    hint = `已去掉 www.，${h} 和它的所有子域名都会匹配`
  }
  else if (!hint) {
    hint = fromUrl ? `取网址里的域名，${h} 的子域名也会匹配` : `${h} 的所有子域名也会匹配`
  }
  return [{ category: 'domainSuffix', value: h, input, hint }]
}

function classifyPrefixed(input: string, prefix: string, rest: string): One | null {
  switch (prefix) {
    case 'geosite':
    case 'geoip': {
      if (!rest)
        return err(input, `${prefix}: 后面要写分类名，例如 ${prefix === 'geosite' ? 'geosite:netflix' : 'geoip:cn'}`)
      if (!NAME_RE.test(rest))
        return err(input, `分类名 “${rest}” 只能包含小写字母、数字和 !@._-`)
      return [{ category: prefix, value: rest, input }]
    }
    case '关键词':
    case 'keyword': {
      if (!rest)
        return err(input, '关键词: 后面要写词语，例如 关键词:google')
      return [{ category: 'domainKeyword', value: rest, input, hint: `网址中包含 “${rest}” 的网站都会匹配` }]
    }
    case 'full':
    case '精确': {
      const ascii = toAsciiHost(rest.replace(/\.$/, ''))
      if (!ascii || !isDomain(ascii))
        return err(input, `“${rest}” 不是有效的域名`)
      return [{ category: 'domain', value: ascii, input, hint: '只匹配这一个域名，不含子域名' }]
    }
    case 'domain':
    case 'suffix':
    case 'domain-suffix':
      return classifyHost(input, rest, false)
    default:
      return null
  }
}

/** Classifies one token (already split). */
export function classifyToken(raw: string): One {
  const input = raw.trim()
  const t = input.replace(/：/g, ':').replace(/。/g, '.').toLowerCase()
  if (!t)
    return err(input, '内容为空')

  // prefix:value  (geosite:netflix, 关键词:google, full:api.openai.com …)
  const pm = /^([a-z-]+|关键词|精确):(.*)$/.exec(t)
  if (pm && !/^\d/.test(pm[2]!)) {
    const r = classifyPrefixed(input, pm[1]!, pm[2]!.trim())
    if (r)
      return r
  }

  // full URL
  if (/^[a-z][a-z0-9+.-]*:\/\//.test(t)) {
    let u: URL
    try {
      u = new URL(t)
    }
    catch {
      return err(input, `网址 “${input}” 格式不对`)
    }
    let host = u.hostname
    if (host.startsWith('['))
      host = host.slice(1, -1)
    if (!host)
      return err(input, `网址 “${input}” 里没有域名`)
    const r = classifyHost(input, host, true)
    if (!Array.isArray(r))
      return r
    if (u.port) {
      const p = portItem(input, Number(u.port))
      p.hint = `网址写明了端口，只匹配 ${u.port} 端口`
      return [...r, p]
    }
    return r
  }

  // port range 8000-9000 / 8000:9000 / 8000~9000
  const rm = /^(\d{1,5})\s*[-:~]\s*(\d{1,5})$/.exec(t)
  if (rm) {
    let a = Number(rm[1])
    let b = Number(rm[2])
    if (!isPort(a) || !isPort(b))
      return err(input, `端口范围 “${input}” 无效，端口应在 1–65535 之间`)
    if (a > b)
      [a, b] = [b, a]
    if (a === b)
      return [portItem(input, a)]
    return [{ category: 'portRange', value: `${a}:${b}`, input, hint: `${a} 到 ${b} 之间的所有端口` }]
  }

  // single port
  if (/^\d+$/.test(t)) {
    const n = Number(t)
    if (!isPort(n))
      return err(input, `端口 “${input}” 无效，应在 1–65535 之间`)
    return [portItem(input, n)]
  }

  // CIDR
  const cm = /^(.+)\/(\d{1,3})$/.exec(t)
  if (cm && !cm[1]!.includes('/')) {
    const bits = Number(cm[2])
    const v4 = parseIPv4(cm[1]!)
    if (v4) {
      if (bits > 32)
        return err(input, `“${input}” 的掩码位数不能超过 32`)
      return [{ category: 'ipCidr', value: `${v4}/${bits}`, input }]
    }
    const v6 = parseIPv6(cm[1]!)
    if (v6) {
      if (bits > 128)
        return err(input, `“${input}” 的掩码位数不能超过 128`)
      return [{ category: 'ipCidr', value: `${v6}/${bits}`, input }]
    }
  }

  // bare IPv4 / IPv6
  const v4 = parseIPv4(t)
  if (v4)
    return [{ category: 'ipCidr', value: `${v4}/32`, input }]
  const v6 = parseIPv6(t)
  if (v6)
    return [{ category: 'ipCidr', value: `${v6}/128`, input }]

  // [v6]:port or host:port without scheme
  const bm = /^\[([^\]]+)\]:(\d+)$/.exec(t)
  const hm = bm ?? /^([^:/]+):(\d+)$/.exec(t)
  if (hm) {
    const r = classifyHost(input, hm[1]!, false)
    if (!Array.isArray(r))
      return r
    const n = Number(hm[2])
    if (!isPort(n))
      return err(input, `端口 “${hm[2]}” 无效，应在 1–65535 之间`)
    const p = portItem(input, n)
    p.hint = `写明了端口，只匹配 ${n} 端口`
    return [...r, p]
  }

  // host with a path but no scheme: openai.com/chat
  if (/^[^/\s]+\/\S*$/.test(t))
    return classifyToken(`http://${t}`)

  return classifyHost(input, t, false)
}

/** Classifies a whole input (one item or a pasted list). Duplicates are dropped. */
export function classify(input: string): SmartResult {
  const items: SmartItem[] = []
  const errors: SmartError[] = []
  const seen = new Set<string>()
  for (const tok of splitTokens(input)) {
    const r = classifyToken(tok)
    if (!Array.isArray(r)) {
      errors.push(r)
      continue
    }
    for (const it of r) {
      const k = `${it.category}\0${it.value}`
      if (seen.has(k))
        continue
      seen.add(k)
      items.push(it)
    }
  }
  return { items, errors }
}

/** Builds the RuleMatch for one new rule from the classified items. */
export function itemsToMatch(items: readonly SmartItem[]): RuleMatch {
  const m: RuleMatch = {}
  for (const it of items) {
    if (it.category === 'port') {
      ;(m.port ??= []).push(Number(it.value))
      continue
    }
    ;(m[it.category] ??= []).push(it.value)
  }
  return m
}

/**
 * Warns when the items mix destinations with ports: in a single rule they are
 * AND-ed ("github.com AND port 22"), which surprises people pasting a list.
 */
export function mixWarning(items: readonly SmartItem[]): string | null {
  const hasPort = items.some(i => i.category === 'port' || i.category === 'portRange')
  const hasDest = items.some(i => i.category !== 'port' && i.category !== 'portRange')
  if (hasPort && hasDest)
    return '同时写了网站和端口：只有「访问这些网站并且用这些端口」时才会命中。如果想分开处理，请分两次添加。'
  return null
}
