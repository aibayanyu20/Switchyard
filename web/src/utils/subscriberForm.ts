// v0.18 订阅用户 edit / 续期 forms and the 设为默认出口 node pick: pure helpers shared by the
// modal and the inline (drawer / wizard) versions. No Vue / API imports (tests/subscriberForm.test.ts).

import type { Subscriber, SubscriberInput, SubscriberRenewInput } from '../api/types.ts'
import { bytesToGb, endOfLocalDay, gbToBytes, localDate } from './subscriptions.ts'

/** 能用哪些服务器: 全部服务器（以后加的也算） / 选择服务器 / v0.31 选择节点 */
export type SubscriberScope = 'all' | 'servers' | 'nodes'

export interface SubscriberFormState {
  name: string
  note: string
  /** 0 = none, -1 = let the server pick / create the first profile */
  ruleProfileId: number
  scope: SubscriberScope
  /** 选择服务器 (in node mode: the servers of the chosen nodes, so switching to 选择服务器 keeps them) */
  serverIds: number[]
  /** 选择节点: node ids */
  nodeIds: number[]
  quotaGb: number | null
  quotaResetDay: number
  /** local YYYY-MM-DD, '' = never */
  expiresAt: string
  includeExternal: boolean
  /** 我的网络有 IPv6（IPv6 也走代理） */
  ipv6Proxy: boolean
  enabled: boolean
}

/** form state for editing `s`, or for a new user (`firstProfileId` = the first rule profile, if any) */
export function subscriberFormState(s: Subscriber | null, firstProfileId?: number): SubscriberFormState {
  return {
    name: s?.name ?? '',
    note: s?.note ?? '',
    ruleProfileId: s ? (s.ruleProfileId ?? 0) : (firstProfileId ?? -1),
    scope: !s || s.allServers ? 'all' : s.pickNodes ? 'nodes' : 'servers',
    serverIds: [...(s?.serverIds ?? [])],
    nodeIds: [...(s?.nodeIds ?? [])],
    quotaGb: s?.quotaBytes ? bytesToGb(s.quotaBytes) : null,
    quotaResetDay: s ? s.quotaResetDay : 1,
    expiresAt: localDate(s?.expiresAt),
    includeExternal: s?.includeExternal ?? false,
    ipv6Proxy: s?.ipv6Proxy ?? false,
    enabled: s?.enabled ?? true,
  }
}

export function subscriberFormProblems(f: SubscriberFormState): string[] {
  const p: string[] = []
  const n = f.name.trim()
  if (!n)
    p.push('请填写名字')
  else if ([...n].length > 64)
    p.push('名字最多 64 个字')
  if (f.scope === 'servers' && !f.serverIds.length)
    p.push('请至少选一台服务器，或选「全部服务器」')
  if (f.scope === 'nodes' && !f.nodeIds.length)
    p.push('请至少选一个节点，或选「全部服务器」')
  return p
}

export function subscriberFormInput(f: SubscriberFormState): SubscriberInput {
  return {
    name: f.name.trim(),
    note: f.note.trim(),
    ...(f.ruleProfileId >= 0 ? { ruleProfileId: f.ruleProfileId } : {}),
    // all four always sent (an omitted one would keep the stored value)
    allServers: f.scope === 'all',
    pickNodes: f.scope === 'nodes',
    serverIds: f.scope === 'servers' ? [...f.serverIds] : [],
    nodeIds: f.scope === 'nodes' ? [...new Set(f.nodeIds)].sort((a, b) => a - b) : [],
    quotaBytes: gbToBytes(f.quotaGb),
    quotaResetDay: f.quotaGb ? f.quotaResetDay : 0,
    expiresAt: f.expiresAt ? endOfLocalDay(f.expiresAt) : '',
    includeExternal: f.includeExternal,
    ipv6Proxy: f.ipv6Proxy,
    enabled: f.enabled,
  }
}

/** true when the form differs from what `s` (or an empty new user) would show */
export function subscriberFormDirty(f: SubscriberFormState, s: Subscriber | null, firstProfileId?: number): boolean {
  const a = subscriberFormInput(f)
  const b = subscriberFormInput(subscriberFormState(s, firstProfileId))
  return JSON.stringify(a) !== JSON.stringify(b)
}

// ---- 我的网络有 IPv6 ----

/** the line under the 「我的网络有 IPv6」 switch: when to leave it off, when to turn it on */
export function ipv6ProxyHint(on: boolean): { type: 'info' | 'warning', text: string } {
  if (on) {
    return {
      type: 'warning',
      text: '只在这个人的网络真的有 IPv6（可以用手机浏览器打开 test-ipv6.com 看看），而且你的服务器也能上 IPv6 网站时才打开。'
        + '否则微信发图片、部分 App 会一直转圈。只对 Clash 和 Shadowrocket 有效，sing-box 不用这个开关也不会绕过代理。',
    }
  }
  return {
    type: 'info',
    text: '默认关闭，适合大多数网络：App 会自动改用 IPv4 走代理。'
      + '如果这个人的网络有真正的 IPv6，用 Clash、Shadowrocket 或 Quantumult X 时，少数 App 自己找到的 IPv6 地址（比如视频通话）可能不经过代理直接连接，介意的话再打开；sing-box 不会绕过代理。'
      + '另外，只要有节点的服务器地址是 IPv6，Shadowrocket 就会自己打开 IPv6（和打开这个开关一样）。',
  }
}

// ---- 续期 ----

export interface RenewFormState {
  days: number | null
  addGb: number | null
  resetUsage: boolean
}

/** defaults: 30 more days when the user has an expiry, nothing otherwise */
export function renewFormState(s: { expiresAt: string | null } | null): RenewFormState {
  return { days: s?.expiresAt ? 30 : null, addGb: null, resetUsage: false }
}

export function renewValid(f: RenewFormState): boolean {
  return (f.days ?? 0) > 0 || (f.addGb ?? 0) > 0 || f.resetUsage
}

export function renewInput(f: RenewFormState): SubscriberRenewInput {
  const body: SubscriberRenewInput = {}
  if (f.days && f.days > 0)
    body.days = f.days
  const add = gbToBytes(f.addGb)
  if (add)
    body.addBytes = add
  if (f.resetUsage)
    body.resetUsage = true
  return body
}

// ---- 设为设备默认出口 ----

/** the generated node to preselect: lowest measured delay (failed / untested last), else the first id */
export function fastestNodeId(ids: number[], nodes: { id: number, latencyMs?: number | null }[]): number | undefined {
  const score = (ms: number | null | undefined) => (typeof ms === 'number' && ms >= 0 ? ms : Number.POSITIVE_INFINITY)
  let best: number | undefined
  let bestMs = Number.POSITIVE_INFINITY
  for (const id of ids) {
    const n = nodes.find(x => x.id === id)
    if (!n)
      continue
    const ms = score(n.latencyMs)
    if (best === undefined || ms < bestMs) {
      best = id
      bestMs = ms
    }
  }
  return best ?? ids[0]
}
