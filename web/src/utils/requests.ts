// 待处理请求 (v0.25): pure helpers (unit-tested with node:test).

import type { RequestInspect, RequestItem, RequestKind, RequestLogSettings, RequestScope, RequestSite } from '../api/requests.ts'

export const REQUEST_KINDS: readonly { key: RequestKind, label: string, tone: 'accent' | 'bad' | 'warn' }[] = [
  { key: 'unmatched', label: '没有规则', tone: 'accent' },
  { key: 'blocked', label: '被拦截', tone: 'bad' },
  { key: 'failed', label: '连接失败', tone: 'warn' },
]

export function kindMeta(k: RequestKind) {
  return REQUEST_KINDS.find(x => x.key === k) ?? REQUEST_KINDS[0]!
}

/** one line of the page */
export function siteKey(x: Pick<RequestSite, 'deviceId' | 'kind' | 'site'>): string {
  return `${x.deviceId}|${x.kind}|${x.site}`
}

export interface RequestFilter {
  kind: RequestKind | 'all'
  deviceId: number | null
  q: string
  /** bare IP addresses (mostly apps that talk to their servers directly) */
  ips: boolean
}

export function filterSites(sites: readonly RequestSite[], f: RequestFilter): RequestSite[] {
  const q = f.q.trim().toLowerCase()
  return sites.filter(x =>
    (f.kind === 'all' || x.kind === f.kind)
    && (f.deviceId === null || x.deviceId === f.deviceId)
    && (f.ips || !x.isIp)
    && (!q || x.site.includes(q) || x.hosts.some(h => h.host.includes(q)) || x.deviceName.toLowerCase().includes(q)))
}

/** why the line is there, in one sentence */
export function siteReason(x: Pick<RequestSite, 'kind' | 'rule' | 'error' | 'outbound'>): string {
  switch (x.kind) {
    case 'blocked':
      return x.rule ? `被「${x.rule}」的规则拦截` : '被规则拦截'
    case 'failed':
      return `${x.error || '连接失败'}${x.rule ? `（命中「${x.rule}」）` : ''}`
  }
  return x.outbound === 'block' ? '没有规则匹配，默认拦截' : '没有规则匹配，走默认出口'
}

/** "规则方案「家里」" / "设备「iPad」" / "全局规则" */
export function scopeTitle(s: Pick<RequestScope, 'scope' | 'name' | 'private'>): string {
  return s.scope === 'global' ? '全局规则' : `${s.scope === 'profile' ? (s.private ? '设备专用规则方案' : '规则方案') : '设备'}「${s.name ?? ''}」`
}

/** who a change of that list affects */
export function scopeReach(s: Pick<RequestScope, 'devices' | 'subscribers'>): string {
  const parts: string[] = []
  if (s.devices.length)
    parts.push(s.devices.length <= 3 ? s.devices.join('、') : `${s.devices.slice(0, 2).join('、')} 等 ${s.devices.length} 台设备`)
  if (s.subscribers)
    parts.push(`${s.subscribers} 个订阅用户`)
  return parts.join('，') || '未登记的设备'
}

export interface RequestAdvice {
  text: string
  /** exit to preselect */
  target?: 'direct'
  category?: string
}

/** What to do with a site, from what the server found out about it. */
export function requestAdvice(kind: RequestKind, i: RequestInspect, hosts = 1): RequestAdvice {
  const label = i.category?.label
  const inList = i.category && i.scopes.some(s => s.categories.some(c => c.name === i.category!.name))
  const proxied = /^(?:node|relay):/.test(i.now.outbound)
  const solved = hosts > 1 ? `${i.host} 不用再加规则，这个网站的其他域名可能还需要。` : '不用再加规则。这条记录 7 天没再出现就会自动删除。'
  if (i.now.layer !== 'default' && i.now.layer !== 'builtin' && kind === 'unmatched')
    return { text: `现在的规则已经能匹配它了，${solved}` }
  if (kind === 'blocked' && i.now.outbound !== 'block' && i.now.outbound !== 'drop')
    return { text: `现在的规则已经不拦截它了，${solved}` }
  if (kind === 'failed' && i.china === true && i.now.outbound === 'direct')
    return { text: '它解析到国内 IP，而且已经是直连，多半是网站本身的问题，换出口不一定有用。' }
  if (kind === 'failed' && i.china !== true && proxied)
    return { text: '它已经走代理节点，但还是连接失败。先检查这个节点是否正常，或者换一个节点。' }
  if (kind !== 'blocked' && label && !inList)
    return { text: `它属于规则库的「${label}」分类，但现在的规则里没有这个分类。可以去规则库添加整个分类，或者只处理这个网站。`, target: i.category?.suggest === 'direct' ? 'direct' : undefined }
  if (kind === 'blocked') {
    return i.china
      ? { text: '确认需要访问再放行。它解析到国内 IP，放行时建议直连。', target: 'direct' }
      : { text: '确认需要访问再放行：广告和统计网站被拦截是正常的。' }
  }
  if (i.china === true)
    return { text: '它解析到国内 IP，建议直连。', target: 'direct' }
  if (i.china === false) {
    if (proxied)
      return { text: '它解析到国外 IP，现在已经走代理节点。能正常打开就不用加规则。' }
    return i.now.outbound === 'direct'
      ? { text: '它解析到国外 IP，现在走的是直连。打不开或很慢时，建议换成代理节点。' }
      : { text: '它解析到国外 IP，建议走代理节点。' }
  }
  return { text: '' }
}

/** a site the user decided about, not in effect yet */
export interface RequestDecision {
  key: string
  item: RequestItem
  /** the rule list it goes into (listKey) */
  list: string
  /** where it goes: item.target, or the exit of item.category */
  exit: string
  /** "规则方案「家里」 → 直连" */
  text: string
}

/** the server takes at most this many at once */
export const MAX_DECISIONS = 100

export function listKey(s: Pick<RequestScope, 'scope' | 'id'>): string {
  return `${s.scope}:${s.id ?? ''}`
}

/** another line that chose another exit for the same site in the same rule list */
function clashes(a: RequestDecision, b: RequestDecision): boolean {
  return a.key !== b.key && a.list === b.list && a.item.host === b.item.host && a.item.exact === b.item.exact && a.exit !== b.exit
}

/**
 * Adds or replaces the decision of a line. A list has one exit per site: other lines that chose
 * another one for it in the same list follow (changed = how many).
 */
export function putDecision(list: readonly RequestDecision[], d: RequestDecision): { list: RequestDecision[], changed: number } {
  let changed = 0
  const rest = list.filter(x => x.key !== d.key).map((x) => {
    if (!clashes(x, d))
      return x
    changed++
    // by exit: a category is no choice for a line that another rule decides
    return { ...x, text: d.text, exit: d.exit, item: { ...x.item, target: d.exit, category: '' } }
  })
  return { list: [...rest, d], changed }
}

/** requests of the device are still recorded under these settings */
export function covered(s: RequestLogSettings, deviceId: number): boolean {
  return s.enabled && (deviceId ? s.deviceIds.includes(deviceId) : s.unknown)
}

/** the hosts offered for 「只处理一个域名」 */
export function hostChoices(x: Pick<RequestSite, 'site' | 'isIp' | 'hosts'>): string[] {
  return x.isIp ? [] : x.hosts.map(h => h.host)
}
