// v0.16 实时推送 (/api/live): protocol parsing, reconnect policy and fallback intervals.
// Pure, no Vue / API imports: unit-tested with node:test (tests/live.test.ts).

import type { LiveEnvelope, LiveHello, LiveTopic } from '../api/types.ts'

/** protocol major version this client speaks */
export const LIVE_PROTOCOL = 1

export const LIVE_TOPICS: readonly LiveTopic[] = ['devices', 'gateway', 'nodes', 'failover', 'host', 'alerts', 'servers', 'serverPing']

/** topics that make the server poll sing-box every 2 s while subscribed */
export const FAST_TOPICS: readonly LiveTopic[] = ['devices', 'gateway', 'nodes']

export function isLiveTopic(t: unknown): t is LiveTopic {
  return typeof t === 'string' && (LIVE_TOPICS as readonly string[]).includes(t)
}

/** close codes (§1.2) */
export const CLOSE_NORMAL = 1000
export const CLOSE_GOING_AWAY = 1001
export const CLOSE_POLICY = 1008
export const CLOSE_UNAUTHORIZED = 4401
export const CLOSE_HEARTBEAT = 4408

/** reconnect: 1 s, 2, 4, 8, 16, capped at 30 s */
export const BACKOFF_BASE_MS = 1000
export const BACKOFF_MAX_MS = 30_000
/** ± share of random jitter */
export const BACKOFF_JITTER = 0.2
/** an open socket that lived at least this long resets the backoff */
export const STABLE_OPEN_MS = 10_000
/** consecutive closes before `open` that switch to HTTP polling (only while no socket has ever opened) */
export const FALLBACK_AFTER_FAILS = 2
/** while polling over HTTP, try the socket again this often */
export const WS_RETRY_MS = 60_000
/** close the socket after the page has been hidden this long */
export const HIDDEN_CLOSE_MS = 10_000
/** no frame for this long (2 × heartbeat + slack) = the socket is dead */
export const STALE_MS = 65_000

/**
 * Delay before reconnect attempt `attempt` (0-based): base·2^attempt capped at max, ± jitter.
 * `rand` is injectable for tests (Math.random-like, 0 ≤ r < 1).
 */
export function backoffMs(attempt: number, rand: () => number = Math.random): number {
  const n = Math.max(0, Math.floor(Number.isFinite(attempt) ? attempt : 0))
  const raw = Math.min(BACKOFF_MAX_MS, BACKOFF_BASE_MS * 2 ** Math.min(n, 16))
  const jitter = raw * BACKOFF_JITTER * (rand() * 2 - 1)
  return Math.max(0, Math.round(raw + jitter))
}

/** ws(s)://host/api/live for the page's location */
export function liveUrl(loc: { protocol: string, host: string }): string {
  return `${loc.protocol === 'https:' ? 'wss' : 'ws'}://${loc.host}/api/live`
}

export type ParsedFrame =
  | { kind: 'hello', hello: LiveHello }
  | { kind: 'topic', topic: LiveTopic, at: string, data: unknown }
  | { kind: 'error', code: string, message: string, topic?: string }
  | { kind: 'pong' }
  | { kind: 'invalid', reason: string }

/** Parse one text frame. Never throws; anything unexpected is `invalid` (and ignored by the store). */
export function parseFrame(raw: unknown): ParsedFrame {
  if (typeof raw !== 'string')
    return { kind: 'invalid', reason: 'not text' }
  let v: unknown
  try {
    v = JSON.parse(raw)
  }
  catch {
    return { kind: 'invalid', reason: 'bad json' }
  }
  if (!v || typeof v !== 'object' || Array.isArray(v))
    return { kind: 'invalid', reason: 'not an object' }
  const env = v as Partial<LiveEnvelope>
  const t = env.t
  if (t === 'pong')
    return { kind: 'pong' }
  if (t === 'hello') {
    const d = env.data as Partial<LiveHello> | undefined
    if (!d || typeof d !== 'object' || typeof d.v !== 'number')
      return { kind: 'invalid', reason: 'bad hello' }
    return {
      kind: 'hello',
      hello: {
        v: d.v,
        topics: Array.isArray(d.topics) ? d.topics.filter(isLiveTopic) : [],
        heartbeatSec: num(d.heartbeatSec, 25),
        fastIntervalSec: num(d.fastIntervalSec, 2),
        slowIntervalSec: num(d.slowIntervalSec, 10),
      },
    }
  }
  if (t === 'error') {
    const d = (env.data ?? {}) as { code?: unknown, message?: unknown, topic?: unknown }
    return {
      kind: 'error',
      code: typeof d.code === 'string' ? d.code : '',
      message: typeof d.message === 'string' ? d.message : '',
      topic: typeof d.topic === 'string' ? d.topic : undefined,
    }
  }
  if (isLiveTopic(t)) {
    if (env.data === undefined || env.data === null || typeof env.data !== 'object')
      return { kind: 'invalid', reason: `no data for ${t}` }
    return { kind: 'topic', topic: t, at: typeof env.at === 'string' ? env.at : '', data: env.data }
  }
  return { kind: 'invalid', reason: `unknown frame ${String(t)}` }
}

/** the server speaks a protocol this client understands */
export function helloSupported(h: LiveHello): boolean {
  return h.v === LIVE_PROTOCOL
}

/** client → server frames */
export function subMessage(topics: readonly LiveTopic[]): string {
  return JSON.stringify({ op: 'sub', topics: [...topics] })
}
export function unsubMessage(topics: readonly LiveTopic[]): string {
  return JSON.stringify({ op: 'unsub', topics: [...topics] })
}

/** What to do after a close. Pure decision so the policy is testable. */
export type CloseAction =
  | { action: 'unauthorized' }
  | { action: 'fallback' }
  | { action: 'reconnect', delayMs: number, attempt: number }
  | { action: 'stop' }

export interface CloseInput {
  code: number
  /** the socket reached `open` before closing */
  opened: boolean
  /** ms the socket stayed open (0 when never opened) */
  openMs: number
  /** consecutive closes before `open` so far (before this one) */
  failsBeforeOpen: number
  /** reconnect attempts since the last stable open */
  attempt: number
  /** we closed it on purpose (hidden tab, nothing subscribed) */
  intentional: boolean
  /**
   * a socket has said hello on this page before. Then WebSocket works through whatever proxy
   * is in front, and failed handshakes mean the server is briefly away (restart, upgrade, laptop
   * waking up): keep reconnecting with backoff instead of switching to HTTP polling.
   */
  everOpened?: boolean
}

export interface CloseDecision {
  next: CloseAction
  failsBeforeOpen: number
  attempt: number
}

export function decideOnClose(i: CloseInput, rand: () => number = Math.random): CloseDecision {
  if (i.code === CLOSE_UNAUTHORIZED)
    return { next: { action: 'unauthorized' }, failsBeforeOpen: 0, attempt: 0 }
  if (i.intentional)
    return { next: { action: 'stop' }, failsBeforeOpen: i.failsBeforeOpen, attempt: i.attempt }
  // 1008 = the server refused what we sent: retrying the same thing won't help, use HTTP
  if (i.code === CLOSE_POLICY)
    return { next: { action: 'fallback' }, failsBeforeOpen: 0, attempt: 0 }
  const fails = i.opened ? 0 : i.failsBeforeOpen + 1
  if (!i.opened && !i.everOpened && fails >= FALLBACK_AFTER_FAILS)
    return { next: { action: 'fallback' }, failsBeforeOpen: fails, attempt: 0 }
  const attempt = i.opened && i.openMs >= STABLE_OPEN_MS ? 0 : i.attempt
  return { next: { action: 'reconnect', delayMs: backoffMs(attempt, rand), attempt }, failsBeforeOpen: fails, attempt: attempt + 1 }
}

/** default HTTP fallback intervals per topic (§6.1) */
export function fallbackDefaultMs(topic: LiveTopic, fast = false): number {
  switch (topic) {
    case 'devices':
      return fast ? 2000 : 10_000
    case 'gateway':
    case 'nodes':
      return 4000
    case 'host':
      return 30_000
    case 'failover':
      return 15_000
    case 'alerts':
      return 60_000
    // v0.33: both from one GET /api/servers/status (the 实时状态 ages out after 10 s)
    case 'servers':
    case 'serverPing':
      return 3000
  }
}

/** shortest requested interval among acquirers (ignores bad values; default when none) */
export function shortestInterval(requested: readonly (number | undefined)[], fallback: number): number {
  let best = Number.POSITIVE_INFINITY
  for (const r of requested) {
    if (typeof r === 'number' && Number.isFinite(r) && r >= 500)
      best = Math.min(best, r)
  }
  return Number.isFinite(best) ? best : fallback
}

function num(v: unknown, d: number): number {
  return typeof v === 'number' && Number.isFinite(v) && v > 0 ? v : d
}

// ---------------------------------------------------------------------------
// status pill and staleness
// ---------------------------------------------------------------------------

export type LiveModeName = 'idle' | 'connecting' | 'ws' | 'http'

export interface LiveIndicatorView {
  tone: 'ok' | 'warn' | 'neutral'
  label: string
  tip: string
}

/**
 * What the status pill says. `everConnected`: a socket has said hello on this page (so
 * 'connecting' is a REconnect); `httpFailing`: the HTTP fallback's last requests failed.
 */
export function liveIndicatorView(mode: LiveModeName, everConnected: boolean, httpFailing = false): LiveIndicatorView | null {
  switch (mode) {
    case 'ws':
      return { tone: 'ok', label: '实时', tip: '网速和流量由服务器实时推送' }
    case 'connecting':
      return everConnected
        ? { tone: 'warn', label: '重连中…', tip: '实时连接断开了，正在重新连接；数字可能稍有延迟' }
        : { tone: 'neutral', label: '连接中…', tip: '正在建立实时连接' }
    case 'http':
      return httpFailing
        ? { tone: 'warn', label: '连不上', tip: '暂时连不上 Switchyard，正在重试；页面上的数字是之前的' }
        : { tone: 'neutral', label: '轮询', tip: '反向代理未开启 WebSocket，已改为定时刷新' }
    default:
      return null
  }
}

/** topics whose numbers are rates / running totals (they go stale with age) */
const RATE_TOPICS: readonly LiveTopic[] = ['devices', 'gateway', 'nodes', 'host', 'servers']

/** expected push interval over the socket while subscribed (server: 2 s poll, host 10 s, servers at least every 5 s) */
function wsIntervalMs(t: LiveTopic): number {
  if (t === 'host')
    return 10_000
  return t === 'servers' ? 5000 : 2000
}

export interface StaleInput {
  topic: LiveTopic
  mode: LiveModeName
  /** ms of the last value received for the topic (0 = never) */
  receivedAt: number
  now: number
  /** HTTP fallback interval for the topic (used in 'http' mode) */
  fallbackMs: number
}

/**
 * The shown value of a topic is old: we are reconnecting (it stopped updating), or no fresh
 * value arrived for 3 expected intervals (at least 10 s) — the HTTP fallback's requests fail,
 * or the socket went quiet. No value yet = not stale (the page shows 「—」 instead).
 * Change-only topics (failover, alerts, serverPing) only go stale while reconnecting.
 */
export function topicStale(i: StaleInput): boolean {
  if (!i.receivedAt)
    return false
  if (i.mode === 'connecting')
    return true
  if (i.mode === 'idle' || !RATE_TOPICS.includes(i.topic))
    return false
  const every = i.mode === 'http' ? i.fallbackMs : wsIntervalMs(i.topic)
  return i.now - i.receivedAt > Math.max(10_000, 3 * every)
}

// ---------------------------------------------------------------------------
// HTTP fallback request gate
// ---------------------------------------------------------------------------

export interface FetchToken<K> {
  key: K
  epoch: number
}

/**
 * At most one fallback request per key in flight (a slow link must not stack requests, each
 * renewing the server's fast lease), and responses of an earlier epoch (before leaving / re-
 * entering HTTP mode, or switching to the socket) are dropped instead of overwriting newer data.
 */
export class FetchGate<K> {
  private inflight = new Set<K>()
  private epoch = 0

  /** a token to start a request, or null while one for `key` is still in flight */
  begin(key: K): FetchToken<K> | null {
    if (this.inflight.has(key))
      return null
    this.inflight.add(key)
    return { key, epoch: this.epoch }
  }

  /** the request finished: true when its result may be applied */
  end(t: FetchToken<K>): boolean {
    if (t.epoch !== this.epoch)
      return false
    this.inflight.delete(t.key)
    return true
  }

  /** forget every request in flight; their results will be dropped */
  reset(): void {
    this.epoch++
    this.inflight.clear()
  }
}
