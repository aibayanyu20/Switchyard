import type { Device, DeviceInput } from '@/api/types'
import { hostPort } from './format.ts'

/** PUT /api/devices/{id} body from a device (rules are ignored by that endpoint). */
export function deviceInput(d: Device, patch: Partial<Omit<DeviceInput, 'rules'>> = {}): Omit<DeviceInput, 'rules'> {
  return {
    name: d.name,
    note: d.note,
    access: d.access,
    username: d.username,
    password: d.password,
    defaultOutbound: d.defaultOutbound,
    enabled: d.enabled,
    ...patch,
  }
}

export interface ConnectionStrings {
  endpoint: string
  socks: string
  http: string
  exportCmd: string
  curlCmd: string
}

/**
 * RFC 3986 userinfo encoding: encodeURIComponent plus the sub-delims it leaves alone (! ' ( ) *),
 * so the URI never carries shell metacharacters.
 */
export function encodeUserinfo(s: string): string {
  return encodeURIComponent(s).replace(/[!'()*]/g, c => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)
}

/** POSIX single-quote a shell word: 'abc' with each ' written as '\''. */
export function shellQuote(s: string): string {
  return `'${s.replace(/'/g, `'\\''`)}'`
}

const WILDCARD_HOSTS = new Set(['', '0.0.0.0', '::', '[::]'])

/**
 * Host to put into connection strings. A wildcard listen address is useless to a remote device,
 * so when publicHost is unset it falls back to the host the UI was opened from.
 */
export function proxyHost(publicHost: string | undefined, listen: string | undefined, pageHost: string | undefined): string {
  if (publicHost)
    return publicHost
  if (listen && !WILDCARD_HOSTS.has(listen))
    return listen
  return pageHost || '<服务器地址>'
}

/** Builds copyable connection strings. Credentials are percent-encoded; shell commands quote the URI. */
export function connectionStrings(host: string, port: number, user: string, pass: string): ConnectionStrings {
  const ep = hostPort(host, port)
  const cred = `${encodeUserinfo(user)}:${encodeUserinfo(pass)}`
  const socks = `socks5h://${cred}@${ep}`
  return {
    endpoint: ep,
    socks,
    http: `http://${cred}@${ep}`,
    exportCmd: `export ALL_PROXY=${shellQuote(socks)}`,
    curlCmd: `curl -x ${shellQuote(socks)} https://ifconfig.me`,
  }
}
