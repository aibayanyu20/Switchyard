// v0.13 出口 DNS of a self-hosted exit server: presets and a light client
// check (the server validates for real). Pure: unit-tested in tests/exitDns.test.ts.

export interface ExitDnsPreset {
  key: string
  label: string
  value: string
  hint: string
}

/** '' = the server's own system resolver; '__custom' is the free-text choice */
export const EXIT_DNS_PRESETS: ExitDnsPreset[] = [
  { key: 'system', label: '系统默认', value: '', hint: '用服务器自己的 DNS（服务商提供，/etc/resolv.conf）' },
  { key: 'cloudflare', label: 'Cloudflare 1.1.1.1', value: '1.1.1.1', hint: '速度快、全球节点多' },
  { key: 'google', label: 'Google 8.8.8.8', value: '8.8.8.8', hint: '解析结果和 Google 自家服务最一致' },
  { key: 'quad9', label: 'Quad9 9.9.9.9', value: '9.9.9.9', hint: '会拦截已知的恶意网站' },
]
export const CUSTOM_KEY = 'custom'

/** preset key of a stored value (anything not a preset is 「自定义」) */
export function exitDnsKey(value: string | undefined): string {
  const v = (value ?? '').trim()
  return EXIT_DNS_PRESETS.find(p => p.value === v)?.key ?? CUSTOM_KEY
}

/** short display text, e.g. for the drawer */
export function exitDnsLabel(value: string | undefined): string {
  const v = (value ?? '').trim()
  return EXIT_DNS_PRESETS.find(p => p.value === v)?.label ?? v
}

const SCHEMES = ['udp', 'tcp', 'tls', 'quic', 'https', 'h3']

/** Chinese problem text for a custom value, '' when it looks fine */
export function exitDnsProblem(value: string): string {
  const v = value.trim()
  if (!v)
    return '请填 DNS 地址，或选「系统默认」'
  if (v.length > 512)
    return '地址太长了'
  if (/\s/.test(v))
    return '地址里不能有空格'
  let host = v
  const m = /^([a-z0-9]+):\/\/(.*)$/i.exec(v)
  if (m) {
    const scheme = m[1]!.toLowerCase()
    if (!SCHEMES.includes(scheme))
      return `不支持 ${scheme}://，可以用 ${SCHEMES.map(s => `${s}://`).join('、')}`
    const rest = m[2]!
    const slash = rest.indexOf('/')
    host = slash < 0 ? rest : rest.slice(0, slash)
    if (slash >= 0 && rest.slice(slash) !== '/' && scheme !== 'https' && scheme !== 'h3')
      return `${scheme}:// 地址不能带路径`
  }
  // strip the port: [v6]:53, v4:53, name:53 (a bare v6 has several colons)
  const br = /^\[([^\]]+)\](?::(\d+))?$/.exec(host)
  let port = ''
  if (br) {
    host = br[1]!
    port = br[2] ?? ''
  }
  else if ((host.match(/:/g) ?? []).length === 1) {
    [host, port] = host.split(':') as [string, string]
  }
  if (!host)
    return '缺少主机地址'
  if (port && (!/^\d+$/.test(port) || Number(port) < 1 || Number(port) > 65535))
    return `端口 ${port} 无效`
  const ipv6 = host.includes(':')
  // all-digit last label: meant as an IPv4 (256.1.1.1, 8.8.8 are typos)
  if (!ipv6 && /(?:^|\.)\d+$/.test(host)) {
    const parts = host.split('.')
    if (parts.length !== 4 || parts.some(p => !/^\d{1,3}$/.test(p) || Number(p) > 255))
      return `IP 地址 ${host} 无效`
    return ''
  }
  if (!ipv6 && !/^[a-z0-9-]+(?:\.[a-z0-9-]+)*$/i.test(host))
    return `主机 ${host} 无效`
  return ''
}
