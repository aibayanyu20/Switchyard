// Status vocabulary: one tone + label per object state (StatusBadge everywhere). Pure.

import type { ConfigStatus, Device, DeviceActivity, DeviceCheck, Node, Relay } from '../api/types.ts'

export type Tone = 'ok' | 'warn' | 'bad' | 'neutral' | 'info' | 'busy'

export interface ToneLabel { tone: Tone, label: string }

/** a 检测 result older than this is shown as stale */
export const CHECK_STALE_MS = 30 * 60_000

/**
 * 使用中 / 暂无连接 / 已停用 (proxy) · 在线 / 没看到流量 (旁路由) · 检测失败. Never red.
 * A failed 检测 in the last 30 min wins over activity, unless real traffic was seen more than
 * a minute after it (the check's own test traffic must not read as 使用中).
 */
export function deviceTone(
  d: Pick<Device, 'enabled' | 'access'> & Partial<Pick<Device, 'lastCheck'>>,
  act: Pick<DeviceActivity, 'online' | 'connections'> & Partial<Pick<DeviceActivity, 'gatewayConnections' | 'gatewayLastSeen' | 'lastSeen'>> | undefined,
  now = Date.now(),
): ToneLabel {
  if (!d.enabled)
    return { tone: 'neutral', label: '已停用' }
  const c = d.lastCheck
  if (c && !c.ok && c.checkedAt) {
    const t = Date.parse(c.checkedAt)
    const seen = act?.lastSeen ? Date.parse(act.lastSeen) : Number.NaN
    const trafficAfter = !Number.isNaN(seen) && seen - t > 60_000
    if (!Number.isNaN(t) && now - t <= CHECK_STALE_MS && !trafficAfter)
      return { tone: 'warn', label: '检测失败' }
  }
  if (d.access === 'gateway') {
    const seen = !!act && (act.online || (act.gatewayConnections ?? 0) > 0)
    return seen ? { tone: 'ok', label: '在线' } : { tone: 'neutral', label: '没看到流量' }
  }
  const live = !!act && (act.online || act.connections > 0)
  return live ? { tone: 'ok', label: '使用中' } : { tone: 'neutral', label: '暂无连接' }
}

/** latency tone: ok < 300 ms, warn < 800 ms, else bad; timeout bad; untested neutral */
export function latencyTone(ms: number | null | undefined): Tone {
  if (ms === null || ms === undefined)
    return 'neutral'
  if (ms < 0)
    return 'bad'
  if (ms < 300)
    return 'ok'
  if (ms < 800)
    return 'warn'
  return 'bad'
}

export function nodeTone(n: Pick<Node, 'enabled' | 'latencyMs'>): ToneLabel {
  if (!n.enabled)
    return { tone: 'neutral', label: '已停用' }
  if (n.latencyMs === null || n.latencyMs === undefined)
    return { tone: 'neutral', label: '未测速' }
  if (n.latencyMs < 0)
    return { tone: 'bad', label: '超时' }
  return { tone: latencyTone(n.latencyMs), label: `${n.latencyMs} ms` }
}

const RELAY_LABELS: Record<string, ToneLabel> = {
  ready: { tone: 'ok', label: '运行中' },
  deploying: { tone: 'busy', label: '部署中' },
  unreachable: { tone: 'warn', label: '连不上' },
  failed: { tone: 'bad', label: '部署失败' },
  new: { tone: 'neutral', label: '未部署' },
}

export function relayTone(r: Pick<Relay, 'status' | 'enabled'>): ToneLabel {
  if (!r.enabled)
    return { tone: 'neutral', label: '已停用' }
  return RELAY_LABELS[r.status] ?? { tone: 'neutral', label: r.status || '未知' }
}

/** 已生效 / 未运行 / 等规则集下载 / 未生效 for a config version */
export function applyTone(v: { status: ConfigStatus | string, held?: boolean } | null | undefined): ToneLabel {
  if (!v)
    return { tone: 'neutral', label: '未应用' }
  if (v.status === 'applied')
    return { tone: 'ok', label: '已生效' }
  if (v.status === 'skipped')
    return { tone: 'neutral', label: '未运行' }
  if (v.held)
    return { tone: 'warn', label: '等规则集下载' }
  return { tone: 'bad', label: '未生效' }
}

/**
 * fresh unless older than 30 min, or a config version was applied after the check
 * (lastAppliedAt = createdAt of the latest applied version).
 */
export function checkFreshness(
  check: Pick<DeviceCheck, 'checkedAt'> | null | undefined,
  lastAppliedAt: string | null | undefined,
  now = Date.now(),
): 'fresh' | 'stale' {
  if (!check?.checkedAt)
    return 'stale'
  const t = Date.parse(check.checkedAt)
  if (Number.isNaN(t) || now - t > CHECK_STALE_MS)
    return 'stale'
  if (lastAppliedAt) {
    const a = Date.parse(lastAppliedAt)
    if (!Number.isNaN(a) && a > t)
      return 'stale'
  }
  return 'fresh'
}
