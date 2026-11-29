// Form model for 手动填写 (v0.8): a per-protocol form <-> sing-box outbound JSON.
// Pure and unit-tested (tests/outbound-form.test.ts). Keys the form does not manage are kept
// when the protocol stays the same, so editing a node through the form never drops settings.

import type { OutboundObject } from '../api/types.ts'

export type FormProtocol = 'socks' | 'http' | 'shadowsocks' | 'vmess' | 'vless' | 'trojan' | 'hysteria2'
/** 'json' = 其他（JSON）: edit the raw outbound */
export type ManualProtocol = FormProtocol | 'json'
export type FormTransport = 'tcp' | 'ws' | 'grpc'

export const FORM_PROTOCOLS: { value: ManualProtocol, label: string }[] = [
  { value: 'socks', label: 'SOCKS5' },
  { value: 'http', label: 'HTTP' },
  { value: 'shadowsocks', label: 'Shadowsocks' },
  { value: 'vmess', label: 'VMess' },
  { value: 'vless', label: 'VLESS' },
  { value: 'trojan', label: 'Trojan' },
  { value: 'hysteria2', label: 'Hysteria2' },
  { value: 'json', label: '其他（JSON）' },
]

export const SS_METHODS = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
  '2022-blake3-chacha20-poly1305',
  'aes-128-gcm',
  'aes-256-gcm',
  'chacha20-ietf-poly1305',
  'xchacha20-ietf-poly1305',
  'none',
]

export interface OutboundForm {
  type: FormProtocol
  server: string
  port: number | null
  /** socks / http (optional) */
  username: string
  /** socks / http (optional), shadowsocks / trojan / hysteria2 (required) */
  password: string
  /** shadowsocks */
  method: string
  /** vmess / vless */
  uuid: string
  /** vmess (高级) */
  alterId: number
  /** vless (高级) */
  flow: string
  /** vmess / vless */
  transport: FormTransport
  /** ws path or grpc service name */
  path: string
  /** ws Host header */
  host: string
  /** vmess / vless switch; trojan / hysteria2 always use TLS */
  tls: boolean
  sni: string
  insecure: boolean
  /** vless */
  reality: boolean
  publicKey: string
  shortId: string
  /** hysteria2 (高级) */
  upMbps: number | null
  downMbps: number | null
}

const PROTOCOLS = new Set<string>(['socks', 'http', 'shadowsocks', 'vmess', 'vless', 'trojan', 'hysteria2'])
const TRANSPORTS = new Set<string>(['ws', 'grpc'])
const TLS_SWITCH = new Set<FormProtocol>(['vmess', 'vless'])
const TLS_ALWAYS = new Set<FormProtocol>(['trojan', 'hysteria2'])
const HAS_TRANSPORT = new Set<FormProtocol>(['vmess', 'vless'])

/** Top-level keys the form manages per protocol (besides type / server / server_port / tag). */
const MANAGED: Record<FormProtocol, string[]> = {
  socks: ['username', 'password'],
  http: ['username', 'password'],
  shadowsocks: ['method', 'password'],
  vmess: ['uuid', 'alter_id', 'transport', 'tls'],
  vless: ['uuid', 'flow', 'transport', 'tls'],
  trojan: ['password', 'tls'],
  hysteria2: ['password', 'tls', 'up_mbps', 'down_mbps'],
}
/** Keys that are harmless to keep and need no 「表单不支持的设置」 notice. */
const IGNORED: Record<FormProtocol, string[]> = {
  socks: ['version'],
  http: [],
  shadowsocks: [],
  vmess: ['security'],
  vless: [],
  trojan: [],
  hysteria2: [],
}
const TLS_KEYS = ['enabled', 'server_name', 'insecure', 'reality', 'utls']
const REALITY_KEYS = ['enabled', 'public_key', 'short_id']

export function emptyOutboundForm(type: FormProtocol = 'socks'): OutboundForm {
  return {
    type,
    server: '',
    port: null,
    username: '',
    password: '',
    method: '2022-blake3-aes-128-gcm',
    uuid: '',
    alterId: 0,
    flow: '',
    transport: 'tcp',
    path: '',
    host: '',
    tls: type === 'vless' || type === 'trojan' || type === 'hysteria2',
    sni: '',
    insecure: false,
    reality: false,
    publicKey: '',
    shortId: '',
    upMbps: null,
    downMbps: null,
  }
}

function obj(v: unknown): Record<string, unknown> | null {
  return typeof v === 'object' && v !== null && !Array.isArray(v) ? v as Record<string, unknown> : null
}
function str(v: unknown): string {
  return typeof v === 'string' ? v : ''
}
function num(v: unknown): number | null {
  return typeof v === 'number' && Number.isFinite(v) ? v : null
}
function clone<T>(v: T): T {
  return JSON.parse(JSON.stringify(v)) as T
}

/**
 * Whether the form can edit this outbound: 'full', 'partial' (it has keys the form does not
 * manage; they are kept) or 'none' (unsupported type / transport: edit as JSON).
 */
export function formSupport(o: OutboundObject | null | undefined): 'full' | 'partial' | 'none' {
  if (!o || typeof o.type !== 'string' || !PROTOCOLS.has(o.type))
    return 'none'
  const type = o.type as FormProtocol
  const tr = obj(o.transport)
  if (tr && (!HAS_TRANSPORT.has(type) || !TRANSPORTS.has(str(tr.type))))
    return 'none'
  return unknownKeys(o).length ? 'partial' : 'full'
}

/** Dotted paths of the keys the form does not manage (shown as 「表单不支持的设置」). */
export function unknownKeys(o: OutboundObject): string[] {
  const type = o.type as FormProtocol
  if (!PROTOCOLS.has(type))
    return []
  const known = new Set(['type', 'tag', 'server', 'server_port', ...MANAGED[type], ...IGNORED[type]])
  const out: string[] = []
  for (const k of Object.keys(o)) {
    if (!known.has(k))
      out.push(k)
  }
  const tls = obj(o.tls)
  if (tls && known.has('tls')) {
    for (const k of Object.keys(tls)) {
      if (!TLS_KEYS.includes(k))
        out.push(`tls.${k}`)
    }
    const reality = obj(tls.reality)
    if (reality) {
      if (type !== 'vless')
        out.push('tls.reality')
      else {
        for (const k of Object.keys(reality)) {
          if (!REALITY_KEYS.includes(k))
            out.push(`tls.reality.${k}`)
        }
      }
    }
  }
  const tr = obj(o.transport)
  if (tr && known.has('transport')) {
    const allowed = tr.type === 'ws' ? ['type', 'path', 'headers'] : ['type', 'service_name']
    for (const k of Object.keys(tr)) {
      if (!allowed.includes(k))
        out.push(`transport.${k}`)
    }
    const headers = obj(tr.headers)
    if (headers) {
      for (const k of Object.keys(headers)) {
        if (k !== 'Host')
          out.push(`transport.headers.${k}`)
      }
    }
  }
  return out
}

/** Form values from an outbound (call formSupport first; unsupported parts read as defaults). */
export function outboundToForm(o: OutboundObject): OutboundForm {
  const type = (PROTOCOLS.has(str(o.type)) ? o.type : 'socks') as FormProtocol
  const f = emptyOutboundForm(type)
  f.server = str(o.server)
  f.port = num(o.server_port)
  f.username = str(o.username)
  f.password = str(o.password)
  if (type === 'shadowsocks')
    f.method = str(o.method) || f.method
  f.uuid = str(o.uuid)
  f.alterId = num(o.alter_id) ?? 0
  f.flow = str(o.flow)
  const tr = obj(o.transport)
  if (tr && TRANSPORTS.has(str(tr.type))) {
    f.transport = tr.type as FormTransport
    f.path = tr.type === 'ws' ? str(tr.path) : str(tr.service_name)
    f.host = str(obj(tr.headers)?.Host)
  }
  const tls = obj(o.tls)
  f.tls = TLS_ALWAYS.has(type) ? true : !!tls && tls.enabled !== false
  if (tls) {
    f.sni = str(tls.server_name)
    f.insecure = tls.insecure === true
    const reality = obj(tls.reality)
    if (reality && reality.enabled !== false) {
      f.reality = true
      f.publicKey = str(reality.public_key)
      f.shortId = str(reality.short_id)
    }
  }
  f.upMbps = num(o.up_mbps)
  f.downMbps = num(o.down_mbps)
  return f
}

function setOrDelete(o: Record<string, unknown>, key: string, v: unknown) {
  if (v === '' || v === null || v === undefined || v === false)
    delete o[key]
  else o[key] = v
}

/**
 * Build the outbound from the form. `base` (the node's current outbound) supplies the keys the
 * form does not manage; it is used only when the protocol is unchanged. No "tag".
 */
export function formToOutbound(f: OutboundForm, base?: OutboundObject | null): OutboundObject {
  const same = !!base && base.type === f.type
  const o: Record<string, unknown> = same ? clone(base!) : {}
  delete o.tag
  for (const k of MANAGED[f.type])
    delete o[k]
  o.type = f.type
  o.server = f.server.trim()
  o.server_port = f.port ?? 0

  switch (f.type) {
    case 'socks':
    case 'http':
      setOrDelete(o, 'username', f.username.trim())
      setOrDelete(o, 'password', f.password)
      break
    case 'shadowsocks':
      o.method = f.method
      o.password = f.password
      break
    case 'vmess':
      o.uuid = f.uuid.trim()
      if (f.alterId > 0)
        o.alter_id = f.alterId
      break
    case 'vless':
      o.uuid = f.uuid.trim()
      setOrDelete(o, 'flow', f.flow.trim())
      break
    case 'trojan':
    case 'hysteria2':
      o.password = f.password
      break
  }
  if (f.type === 'hysteria2') {
    setOrDelete(o, 'up_mbps', f.upMbps && f.upMbps > 0 ? f.upMbps : null)
    setOrDelete(o, 'down_mbps', f.downMbps && f.downMbps > 0 ? f.downMbps : null)
  }

  // transport (vmess / vless)
  if (HAS_TRANSPORT.has(f.type) && f.transport !== 'tcp') {
    const old = same ? obj(base!.transport) : null
    const t: Record<string, unknown> = old && old.type === f.transport ? clone(old) : {}
    t.type = f.transport
    if (f.transport === 'ws') {
      setOrDelete(t, 'path', f.path.trim())
      const headers = { ...(obj(t.headers) ?? {}) }
      setOrDelete(headers, 'Host', f.host.trim())
      if (Object.keys(headers).length)
        t.headers = headers
      else delete t.headers
    }
    else {
      setOrDelete(t, 'service_name', f.path.trim())
    }
    o.transport = t
  }

  // tls
  const useTls = TLS_ALWAYS.has(f.type) || (TLS_SWITCH.has(f.type) && f.tls)
  if (useTls) {
    const old = same ? obj(base!.tls) : null
    const t: Record<string, unknown> = old ? clone(old) : {}
    t.enabled = true
    setOrDelete(t, 'server_name', f.sni.trim())
    setOrDelete(t, 'insecure', f.insecure)
    if (f.type === 'vless' && f.reality) {
      const r: Record<string, unknown> = { ...(obj(t.reality) ?? {}) }
      r.enabled = true
      r.public_key = f.publicKey.trim()
      setOrDelete(r, 'short_id', f.shortId.trim())
      t.reality = r
      // sing-box: reality clients need uTLS
      if (!obj(t.utls))
        t.utls = { enabled: true, fingerprint: 'chrome' }
    }
    else {
      delete t.reality
    }
    o.tls = t
  }
  return o as OutboundObject
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i

/** First problem of the form ('' = ok). */
export function outboundFormProblem(f: OutboundForm): string {
  if (!f.server.trim())
    return '请填写服务器地址'
  if (/\s/.test(f.server.trim()) || f.server.includes('://'))
    return '服务器地址只填 IP 或域名，不要带 http:// 或空格'
  if (!f.port || f.port < 1 || f.port > 65535)
    return '端口要在 1–65535 之间'
  switch (f.type) {
    case 'shadowsocks':
      if (!f.method)
        return '请选择加密方式'
      if (!f.password && f.method !== 'none')
        return '请填写密码'
      break
    case 'vmess':
    case 'vless':
      if (!f.uuid.trim())
        return '请填写 UUID'
      if (!UUID_RE.test(f.uuid.trim()))
        return 'UUID 格式不对，应类似 xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx'
      if (f.type === 'vless' && f.tls && f.reality && !f.publicKey.trim())
        return 'Reality 需要填写公钥'
      break
    case 'trojan':
    case 'hysteria2':
      if (!f.password)
        return '请填写密码'
      break
  }
  return ''
}

export interface JsonParse { ok: true, value: OutboundObject }
export interface JsonParseError { ok: false, error: string }

/** Parse the 编辑 JSON text: an object with a "type" and without "tag". */
export function parseOutboundJson(text: string): JsonParse | JsonParseError {
  try {
    const v: unknown = JSON.parse(text)
    const o = obj(v)
    if (!o)
      return { ok: false, error: '必须是一个 JSON 对象' }
    if (typeof o.type !== 'string' || !o.type)
      return { ok: false, error: '缺少 "type" 字段' }
    if ('tag' in o)
      return { ok: false, error: '不要填写 "tag"，由系统分配' }
    return { ok: true, value: o as OutboundObject }
  }
  catch (e) {
    return { ok: false, error: e instanceof Error ? e.message : 'JSON 解析失败' }
  }
}

/** Default node name when 名称 is left empty. */
export function defaultNodeName(f: Pick<OutboundForm, 'type' | 'server' | 'port'>): string {
  const label = FORM_PROTOCOLS.find(p => p.value === f.type)?.label ?? f.type
  const server = f.server.trim()
  return server ? `${label} ${server}${f.port ? `:${f.port}` : ''}` : label
}
