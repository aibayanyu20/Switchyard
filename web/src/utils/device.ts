import type { Device, DeviceInput } from '@/api/types'
import { sanitizeBackups } from './failover.ts'
import { hostPort } from './format.ts'

/** PUT /api/devices/{id} body from a device (rules are ignored by that endpoint). */
export function deviceInput(d: Device, patch: Partial<Omit<DeviceInput, 'rules'>> = {}): Omit<DeviceInput, 'rules'> {
  const out: Omit<DeviceInput, 'rules'> = {
    name: d.name,
    note: d.note,
    access: d.access,
    username: d.username,
    password: d.password,
    defaultOutbound: d.defaultOutbound,
    enabled: d.enabled,
    // v0.4: always send both so PUT never depends on "absent = keep"
    inheritNodeRules: d.inheritNodeRules !== false,
    inheritGlobalRules: d.inheritGlobalRules !== false,
    // v0.11: global rules this device skips (absent on old payloads = server keeps its list)
    ...(d.excludedGlobalRules ? { excludedGlobalRules: [...d.excludedGlobalRules] } : {}),
    // v0.20: absent on old payloads = server keeps it
    ...(d.ruleProfileId !== undefined ? { ruleProfileId: d.ruleProfileId ?? 0 } : {}),
    ...patch,
  }
  // v0.16 备用节点: a present list is validated strictly, so the stored one is sent sanitized
  // against the (possibly patched) default outbound; old payloads without it send nothing.
  if (!('backupOutbounds' in patch) && d.backupOutbounds)
    out.backupOutbounds = sanitizeBackups(out.defaultOutbound, d.backupOutbounds)
  return out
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

/**
 * True when the proxy inbound only listens on this machine (127.x / ::1 / localhost), so no VM
 * or other computer can connect to it.
 */
export function isLoopbackListen(listen: string | undefined): boolean {
  const h = (listen || '').trim().toLowerCase().replace(/^\[|\]$/g, '')
  return h === 'localhost' || h === '::1' || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h)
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

// ---------------------------------------------------------------------------
// Per-environment setup snippets (ConnectGuide). All builders are pure; the UI
// masks the password by building once more with PASSWORD_PLACEHOLDER and
// replacing it, so every escaping layer is applied identically.
// ---------------------------------------------------------------------------

export interface ProxyEndpoint {
  host: string
  port: number
  username: string
  password: string
}

/** Alphanumeric only, so it survives every encoding/quoting step unchanged. */
export const PASSWORD_PLACEHOLDER = 'SYPWPLACEHOLDER'

/** Hosts that should never go through the proxy (loopback + private ranges). */
export const DEFAULT_NO_PROXY = ['localhost', '127.0.0.1', '::1', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '.local']

export const PROFILE_PATH = '/etc/profile.d/switchyard-proxy.sh'
export const APT_PATH = '/etc/apt/apt.conf.d/95proxy'
export const DOCKER_DROPIN_DIR = '/etc/systemd/system/docker.service.d'
export const DOCKER_DROPIN_PATH = `${DOCKER_DROPIN_DIR}/http-proxy.conf`
export const TRACE_URL = 'https://www.cloudflare.com/cdn-cgi/trace'

function urls(e: ProxyEndpoint) {
  const s = connectionStrings(e.host, e.port, e.username, e.password)
  return { http: s.http, socks: s.socks, endpoint: s.endpoint }
}

/** `export` lines for http(s)/all/no_proxy in lower and upper case. */
export function envExportLines(e: ProxyEndpoint, noProxy: readonly string[] = DEFAULT_NO_PROXY): string[] {
  const u = urls(e)
  const pairs: [string, string][] = [
    ['http_proxy', u.http],
    ['https_proxy', u.http],
    ['all_proxy', u.socks],
    ['no_proxy', noProxy.join(',')],
  ]
  const lines: string[] = []
  for (const [k, v] of pairs) {
    lines.push(`export ${k}=${shellQuote(v)}`)
    lines.push(`export ${k.toUpperCase()}=${shellQuote(v)}`)
  }
  return lines
}

export function envExportBlock(e: ProxyEndpoint, noProxy?: readonly string[]): string {
  return envExportLines(e, noProxy).join('\n')
}

export function envUnsetBlock(): string {
  return 'unset http_proxy https_proxy all_proxy no_proxy HTTP_PROXY HTTPS_PROXY ALL_PROXY NO_PROXY'
}

/** Writes the exports into /etc/profile.d (every new login shell) and loads them now. */
export function linuxPersistentScript(e: ProxyEndpoint, path = PROFILE_PATH): string {
  return [
    `sudo tee ${path} >/dev/null <<'EOF'`,
    '# Switchyard 代理（删除此文件即可取消）',
    ...envExportLines(e),
    'EOF',
    `. ${path}`,
  ].join('\n')
}

export function aptProxyScript(e: ProxyEndpoint, path = APT_PATH): string {
  const u = urls(e).http
  return [
    `sudo tee ${path} >/dev/null <<'EOF'`,
    `Acquire::http::Proxy "${u}/";`,
    `Acquire::https::Proxy "${u}/";`,
    'EOF',
  ].join('\n')
}

/** systemd unit files treat % as a specifier prefix; percent-encoded credentials need %%. */
export function systemdEscape(s: string): string {
  return s.replace(/%/g, '%%')
}

export function dockerProxyScript(e: ProxyEndpoint, noProxy: readonly string[] = DEFAULT_NO_PROXY, dir = DOCKER_DROPIN_DIR): string {
  const u = systemdEscape(urls(e).http)
  const np = systemdEscape(noProxy.join(','))
  return [
    `sudo mkdir -p ${dir}`,
    `sudo tee ${dir}/http-proxy.conf >/dev/null <<'EOF'`,
    '[Service]',
    `Environment="HTTP_PROXY=${u}"`,
    `Environment="HTTPS_PROXY=${u}"`,
    `Environment="NO_PROXY=${np}"`,
    'EOF',
    'sudo systemctl daemon-reload',
    'sudo systemctl restart docker',
  ].join('\n')
}

export function macosSocksScript(e: ProxyEndpoint, service = 'Wi-Fi'): string {
  const svc = shellQuote(service)
  return [
    `networksetup -setsocksfirewallproxy ${svc} ${shellQuote(e.host)} ${e.port} on ${shellQuote(e.username)} ${shellQuote(e.password)}`,
    `networksetup -setsocksfirewallproxystate ${svc} on`,
  ].join('\n')
}

export function macosSocksOffScript(service = 'Wi-Fi'): string {
  return `networksetup -setsocksfirewallproxystate ${shellQuote(service)} off`
}

/** PowerShell single-quoted string literal ('' escapes '). */
export function psQuote(s: string): string {
  return `'${s.replace(/'/g, `''`)}'`
}

function psPairs(e: ProxyEndpoint): [string, string][] {
  const u = urls(e)
  return [
    ['HTTP_PROXY', u.http],
    ['HTTPS_PROXY', u.http],
    ['ALL_PROXY', u.socks],
    ['NO_PROXY', 'localhost,127.0.0.1,::1'],
  ]
}

export function powershellEnv(e: ProxyEndpoint): string {
  return psPairs(e).map(([k, v]) => `$env:${k} = ${psQuote(v)}`).join('\n')
}

/** Saves the variables for the current Windows user (new windows pick them up). */
export function powershellPersistent(e: ProxyEndpoint): string {
  return psPairs(e).map(([k, v]) => `[Environment]::SetEnvironmentVariable(${psQuote(k)}, ${psQuote(v)}, 'User')`).join('\n')
}

export function verifyCmd(e: ProxyEndpoint, kind: 'socks' | 'http' = 'socks', url = TRACE_URL): string {
  const u = urls(e)
  return `curl -sS -x ${shellQuote(kind === 'socks' ? u.socks : u.http)} ${url}`
}

/** Mask the password in a snippet built with PASSWORD_PLACEHOLDER. */
export function maskSnippet(s: string, mask = '••••••••'): string {
  return s.split(PASSWORD_PLACEHOLDER).join(mask)
}
