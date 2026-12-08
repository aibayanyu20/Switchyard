// 本地解析 (v0.34): names the gateway DNS answers itself with LAN IPs ("git.example.com →
// 192.168.1.10"). Pure helpers, no Vue (unit-tested in tests/localDns.test.ts). The checks mirror
// the server's NormalizeLocalDNS (internal/model/localdns.go): the UI blocks early, the server
// is the authority. IPv4 only in v0.34; the JSON keeps `ips: string[]` so IPv6 can come later.

import type { LocalDnsRecord } from '../api/types.ts'
import { parseIPv6, toAsciiHost } from './smartInput.ts'

/** Limits shared with the server (internal/model/localdns.go). */
export const MAX_LOCAL_DNS = 200
export const MAX_LOCAL_DNS_IPS = 4
export const MAX_LOCAL_DNS_NOTE = 200
const MAX_NAME_LEN = 253

/** One editor row, kept as typed: `ips` is the text of the IP box (several separated by , ， 、 or spaces). */
export interface LocalDnsRow {
  domain: string
  ips: string
  note: string
}

export const LOCAL_DNS_MSG = {
  domain: '域名格式不对（例如 git.example.com 或 nas.home）',
  ipAsDomain: '左边填域名，IP 填右边',
  short: '域名至少要有两段（例如 nas.home）',
  wildcard: '通配只能写成 *.example.com（不包括 example.com 本身）',
  local: '.local 结尾的域名苹果设备不会来这里查，换成 .home 或 .lan',
  noDomain: '还没填域名',
  noIp: '还没填 IP',
  tooManyIps: `IP 最多填 ${MAX_LOCAL_DNS_IPS} 个`,
  noteLong: `备注最多 ${MAX_LOCAL_DNS_NOTE} 个字`,
  noteLine: '备注不能换行',
  tooMany: `本地解析最多 ${MAX_LOCAL_DNS} 条`,
} as const

/** 「10.0.0.0/24」, 「x」 … : the messages that name the typed IP */
export const localDnsIpMsg = {
  cidr: (s: string) => `「${s}」是网段，这里只能填一个 IP`,
  bad: (s: string) => `IP「${s}」格式不对（例如 192.168.1.10）`,
  v6: (s: string) => `「${s}」是 IPv6 地址，暂时只支持 IPv4（例如 192.168.1.10）`,
  unusable: (s: string) => `IP「${s}」不能用，填局域网里那台机器的 IP`,
}

/** The non-blocking warning of a record that points to a public address (same wording as 体检). */
export function localDnsPublicWarning(domain: string, ips: readonly string[]): string {
  return `「${domain}」指向的 ${ips.join('、')} 不是局域网地址。如果那台机器在局域网里，改成它的内网 IP（通常 192.168.、10. 或 172.16–31. 开头）；故意的可以忽略。`
}

// ---------------------------------------------------------------------------
// addresses

/** Go netip.ParseAddr for IPv4: four decimal octets, no leading zeros. */
const V4_RE = /^(?:0|[1-9]\d{0,2})(?:\.(?:0|[1-9]\d{0,2})){3}$/
function strictV4(s: string): boolean {
  return V4_RE.test(s) && s.split('.').every(p => Number(p) <= 255)
}

/** ::ffff:a.b.c.d (canonical ::ffff:a00:1) → a.b.c.d, like netip's Unmap */
function unmapV4(v6: string): string | null {
  const m = /^::ffff:([\da-f]{1,4}):([\da-f]{1,4})$/.exec(v6)
  if (!m)
    return null
  const hi = Number.parseInt(m[1]!, 16)
  const lo = Number.parseInt(m[2]!, 16)
  return [hi >> 8, hi & 255, lo >> 8, lo & 255].join('.')
}

/** a literal netip.ParseAddr would accept (zone included) */
function isIpLiteral(s: string): boolean {
  return strictV4(s) || (s.includes(':') && parseIPv6(s.split('%')[0]!) !== null)
}

function octets(ip: string): number[] {
  return ip.split('.').map(Number)
}

/** 0.0.0.0, 127/8, 224/4 multicast, 240/4 reserved (255.255.255.255 too), 169.254/16 link-local: never the address of a LAN machine */
function unusableV4(ip: string): boolean {
  const [a = 0, b = 0] = octets(ip)
  return ip === '0.0.0.0' || a === 127 || a >= 224 || (a === 169 && b === 254)
}

/** RFC 1918 + 100.64/10 (CGNAT, Tailscale) */
export function isLanIPv4(ip: string): boolean {
  const [a = 0, b = 0] = octets(ip)
  return a === 10 || (a === 172 && b >= 16 && b <= 31) || (a === 192 && b === 168) || (a === 100 && b >= 64 && b <= 127)
}

export function localDnsIpTokens(text: string): string[] {
  return text.split(/[\s,，、]+/).filter(Boolean)
}

/** One typed address → its canonical IPv4, or the problem. */
export function checkLocalDnsIp(raw: string): { ip: string, problem: string } {
  const s = raw.trim()
  const bad = (problem: string) => ({ ip: '', problem })
  if (s.includes('/')) {
    const [a = '', bits = '', ...rest] = s.split('/')
    const prefix = !rest.length && /^(?:0|[1-9]\d{0,2})$/.test(bits)
      && ((strictV4(a) && Number(bits) <= 32) || (!a.includes('%') && parseIPv6(a) !== null && Number(bits) <= 128))
    return bad(prefix ? localDnsIpMsg.cidr(s) : localDnsIpMsg.bad(s))
  }
  let ip = s
  if (s.includes(':')) {
    const v6 = s.includes('%') ? null : parseIPv6(s)
    if (!v6)
      return bad(localDnsIpMsg.bad(s))
    const v4 = unmapV4(v6)
    if (!v4)
      return bad(localDnsIpMsg.v6(s))
    ip = v4
  }
  else if (!strictV4(s)) {
    return bad(localDnsIpMsg.bad(s))
  }
  if (unusableV4(ip))
    return bad(localDnsIpMsg.unusable(ip))
  return { ip, problem: '' }
}

// ---------------------------------------------------------------------------
// domains

/** dnsspec.ValidHostname: letters, digits and '-', no empty label, labels ≤ 63 */
function validHostname(h: string): boolean {
  return h.length > 0 && h.length <= MAX_NAME_LEN && h.split('.').every(l => /^[a-z0-9-]{1,63}$/.test(l))
}

/** no label starts or ends with '-', and the last label is not all digits */
function labelsOk(h: string): boolean {
  const labels = h.split('.')
  return labels.every(l => !l.startsWith('-') && !l.endsWith('-')) && !/^\d+$/.test(labels[labels.length - 1]!)
}

/**
 * The canonical domain of a typed one: lowercase, punycode, no trailing dot; 「.x.com」 and
 * 「+.x.com」 become 「*.x.com」 (= every subdomain, not x.com itself). A pasted address
 * (https://Git.X.com:3000/a) is cut down to its host. Empty input gives no domain and no problem.
 */
export function normalizeLocalDnsDomain(raw: string): { domain: string, problem: string } {
  const bad = (problem: string) => ({ domain: '', problem })
  let d = raw.trim().toLowerCase()
  if (!d)
    return { domain: '', problem: '' }
  // a pasted address (https://…, ssh://git@…:2222/u/r.git): scheme, user, path / query, port
  const scheme = /^[a-z][a-z0-9+.-]*:\/\//.exec(d)
  if (scheme)
    d = d.slice(scheme[0].length)
  d = d.replace(/[/?#].*$/, '')
  if (scheme)
    d = d.replace(/^[^@]*@/, '')
  const bracket = /^\[([^\]]*)\](?::\d*)?$/.exec(d)
  if (bracket)
    d = bracket[1]!
  else if (d.split(':').length === 2)
    d = d.replace(/:\d*$/, '')
  d = d.replace(/\.$/, '')
  let wild = false
  for (const p of ['*.', '+.', '.']) {
    if (d.startsWith(p)) {
      d = d.slice(p.length)
      wild = true
      break
    }
  }
  if (/[*+]/.test(d))
    return bad(LOCAL_DNS_MSG.wildcard)
  if (isIpLiteral(d))
    return bad(LOCAL_DNS_MSG.ipAsDomain)
  const ascii = toAsciiHost(d)
  if (ascii === null)
    return bad(LOCAL_DNS_MSG.domain)
  d = ascii
  if (isIpLiteral(d))
    return bad(LOCAL_DNS_MSG.ipAsDomain)
  if (d === 'local' || d.endsWith('.local'))
    return bad(LOCAL_DNS_MSG.local)
  if (d && !d.includes('.') && validHostname(d))
    return bad(wild ? LOCAL_DNS_MSG.wildcard : LOCAL_DNS_MSG.short)
  const full = wild ? `*.${d}` : d
  if (!validHostname(d) || full.length > MAX_NAME_LEN || !labelsOk(d))
    return bad(LOCAL_DNS_MSG.domain)
  return { domain: full, problem: '' }
}

// ---------------------------------------------------------------------------
// rows

export function localDnsRowEmpty(r: LocalDnsRow): boolean {
  return !r.domain.trim() && !r.ips.trim() && !r.note.trim()
}

/** The rows the page draft keeps: fully empty ones dropped (type-then-clear leaves the draft clean), the rest as typed. */
export function compactLocalDnsRows(rows: readonly LocalDnsRow[]): LocalDnsRow[] {
  return rows.filter(r => !localDnsRowEmpty(r)).map(r => ({ domain: r.domain, ips: r.ips, note: r.note }))
}

/** Stored records → editor rows (IPs joined for the one IP box). */
export function localDnsRows(records: readonly LocalDnsRecord[] | null | undefined): LocalDnsRow[] {
  return (records ?? []).map(r => ({ domain: r.domain ?? '', ips: (r.ips ?? []).join(', '), note: r.note ?? '' }))
}

export interface LocalDnsRowCheck {
  /** nothing typed: ignored */
  empty: boolean
  /** canonical domain, '' when missing or wrong */
  domain: string
  /** canonical, deduped IPv4 addresses that parsed */
  ips: string[]
  domainProblem: string
  ipsProblem: string
  noteProblem: string
  /** the problem is only 「还没填」 (shown after the row is left or a save attempt) */
  domainMissing: boolean
  ipsMissing: boolean
  /** the domain is also on another row (the message already names the rows) */
  duplicate: boolean
  /** non-blocking: a public address */
  warning: string
}

/** Every row checked (row numbers in messages are 1-based positions in `rows`). */
export function checkLocalDnsRows(rows: readonly LocalDnsRow[]): LocalDnsRowCheck[] {
  const out = rows.map((r): LocalDnsRowCheck => {
    const c: LocalDnsRowCheck = { empty: localDnsRowEmpty(r), domain: '', ips: [], domainProblem: '', ipsProblem: '', noteProblem: '', domainMissing: false, ipsMissing: false, duplicate: false, warning: '' }
    if (c.empty)
      return c
    const d = normalizeLocalDnsDomain(r.domain)
    c.domain = d.domain
    c.domainProblem = d.problem
    if (!r.domain.trim()) {
      c.domainProblem = LOCAL_DNS_MSG.noDomain
      c.domainMissing = true
    }
    const tokens = localDnsIpTokens(r.ips)
    for (const t of tokens) {
      const ip = checkLocalDnsIp(t)
      if (ip.problem) {
        c.ipsProblem ||= ip.problem
        continue
      }
      if (!c.ips.includes(ip.ip))
        c.ips.push(ip.ip)
    }
    if (!tokens.length) {
      c.ipsProblem = LOCAL_DNS_MSG.noIp
      c.ipsMissing = true
    }
    else if (!c.ipsProblem && c.ips.length > MAX_LOCAL_DNS_IPS) {
      c.ipsProblem = LOCAL_DNS_MSG.tooManyIps
    }
    const note = r.note.trim()
    // C0/C1 controls (NEL included) and U+2028/U+2029, like the server's unicode.IsControl check
    // eslint-disable-next-line no-control-regex
    c.noteProblem = [...note].length > MAX_LOCAL_DNS_NOTE ? LOCAL_DNS_MSG.noteLong : /[\x00-\x1F\x7F-\x9F\u2028\u2029]/.test(note) ? LOCAL_DNS_MSG.noteLine : ''
    const pub = c.ips.filter(ip => !isLanIPv4(ip))
    if (pub.length && !c.ipsProblem)
      c.warning = localDnsPublicWarning(c.domain || r.domain.trim(), pub)
    return c
  })
  // the same canonical domain twice: an error on every row that has it
  const at = new Map<string, number[]>()
  out.forEach((c, i) => {
    if (c.domain)
      at.set(c.domain, [...(at.get(c.domain) ?? []), i])
  })
  for (const [domain, list] of at) {
    if (list.length < 2)
      continue
    for (const i of list) {
      out[i]!.domainProblem = `第 ${list.map(j => j + 1).join('、')} 条都是「${domain}」，删掉一条`
      out[i]!.duplicate = true
    }
  }
  return out
}

/** The first problem of the list ('' = can be saved), for the save gate. */
export function localDnsProblem(rows: readonly LocalDnsRow[]): string {
  const checks = checkLocalDnsRows(rows)
  if (checks.filter(c => !c.empty).length > MAX_LOCAL_DNS)
    return LOCAL_DNS_MSG.tooMany
  for (const [i, c] of checks.entries()) {
    if (c.duplicate)
      return c.domainProblem
    const p = c.domainProblem || c.ipsProblem || c.noteProblem
    if (p)
      return `第 ${i + 1} 条：${p}`
  }
  return ''
}

/**
 * Editor rows → the `localDns` of the PUT: fully empty rows dropped, domain and IPs canonical,
 * the note trimmed. Only called once localDnsProblem is '' (anything still wrong is sent as typed
 * and the server reports it).
 */
export function localDnsRecords(rows: readonly LocalDnsRow[]): LocalDnsRecord[] {
  return rows.filter(r => !localDnsRowEmpty(r)).map((r) => {
    const ips: string[] = []
    for (const t of localDnsIpTokens(r.ips)) {
      const ip = checkLocalDnsIp(t).ip || t
      if (!ips.includes(ip))
        ips.push(ip)
    }
    return { domain: normalizeLocalDnsDomain(r.domain).domain || r.domain.trim(), ips, note: r.note.trim() }
  })
}
