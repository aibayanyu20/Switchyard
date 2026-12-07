import type { ComputedRef, ShallowRef } from 'vue'
import type { LiveTopic } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { alertsApi, devicesApi, failoverApi, notifyUnauthorized, serversApi, trafficApi } from '@/api'
import {
  CLOSE_NORMAL,
  decideOnClose,
  fallbackDefaultMs,
  FetchGate,
  helloSupported,
  HIDDEN_CLOSE_MS,
  LIVE_TOPICS,
  liveUrl,
  parseFrame,
  shortestInterval,
  STALE_MS,
  subMessage,
  topicStale,
  unsubMessage,
  WS_RETRY_MS,
} from '@/utils/live'

/**
 * v0.16 实时推送: the ONLY owner of the /api/live socket. Components never talk to it directly;
 * they `acquire(topic)` (refcounted) and read `topic(t)`, a shallowRef replaced once per push.
 *
 * - First acquire opens the socket; the last release closes it (1000).
 * - Reconnects with exponential backoff (utils/live.ts); two failed handshakes in a row before
 *   any socket ever opened on this page (a proxy without upgrade), a protocol it doesn't speak
 *   or no WebSocket at all switch to HTTP polling of the existing endpoints (mode 'http'), and
 *   the socket is retried every 60 s from there. Once a socket worked, failures are outages
 *   (restart, upgrade, sleep): it keeps reconnecting instead.
 * - Fallback requests: at most one in flight per endpoint, late answers dropped (FetchGate).
 * - `stale(t)`: the shown value of t is old (reconnecting, or fallback requests failing).
 * - A page hidden for 10 s closes the socket / stops polling, so the server drops back to its
 *   slow cadence; becoming visible reconnects at once and the snapshot-on-sub refreshes data.
 * - Close 4401 (session ended) goes to /login like an HTTP 401.
 */
export type LiveMode = 'idle' | 'connecting' | 'ws' | 'http'

export interface AcquireOptions {
  /** HTTP fallback interval for this acquirer (the shortest one wins) */
  fallbackMs?: number
  /** devices / gateway / nodes: ask the server for its 2 s cadence while polling over HTTP */
  fast?: boolean
}

interface Acquirer {
  fallbackMs?: number
  fast: boolean
}

/** fetchers of the HTTP fallback: gateway + nodes share one request, so do servers + serverPing */
type FetchKey = 'devices' | 'traffic' | 'host' | 'failover' | 'alerts' | 'servers'
const FETCH_OF: Record<LiveTopic, FetchKey> = {
  devices: 'devices',
  gateway: 'traffic',
  nodes: 'traffic',
  host: 'host',
  failover: 'failover',
  alerts: 'alerts',
  servers: 'servers',
  serverPing: 'servers',
}
const FETCH_KEYS: readonly FetchKey[] = ['devices', 'traffic', 'host', 'failover', 'alerts', 'servers']
const CONNECT_TIMEOUT_MS = 8000
const APP_PING_MS = 25_000
/** how often staleness is re-checked while anything is acquired */
const CLOCK_MS = 5000

export const useLiveStore = defineStore('live', () => {
  const mode = ref<LiveMode>('idle')
  const lastMessageAt = ref(0)
  /** a socket said hello on this page: a later 'connecting' is a reconnect */
  const everConnected = ref(false)
  /** the HTTP fallback's last request failed */
  const httpFailing = ref(false)
  /** ms each topic last received a value (0 = never) */
  const receivedAt = ref(Object.fromEntries(LIVE_TOPICS.map(t => [t, 0])) as Record<LiveTopic, number>)
  /** coarse clock for staleness (ticks only while something is acquired) */
  const now = ref(Date.now())
  let clockTimer: ReturnType<typeof setInterval> | undefined
  /** ms until the next reconnect attempt (0 = none scheduled) */
  const retryInMs = ref(0)

  const data = Object.fromEntries(LIVE_TOPICS.map(t => [t, shallowRef<unknown>(null)])) as Record<LiveTopic, ShallowRef<unknown>>
  const acquirers = new Map<LiveTopic, Set<Acquirer>>()

  let ws: WebSocket | null = null
  let opened = false
  let openedAt = 0
  let helloOk = false
  let intentional = false
  /** a socket attempt made from http mode (stay in http until it says hello) */
  let probing = false
  let failsBeforeOpen = 0
  let attempt = 0
  let reconnectTimer: ReturnType<typeof setTimeout> | undefined
  let connectTimer: ReturnType<typeof setTimeout> | undefined
  let pingTimer: ReturnType<typeof setInterval> | undefined
  let probeTimer: ReturnType<typeof setTimeout> | undefined
  let hiddenTimer: ReturnType<typeof setTimeout> | undefined
  let paused = false
  let inHttp = false
  let visibilityBound = false
  const fetchTimers = new Map<FetchKey, { ms: number, fast: boolean, timer: ReturnType<typeof setInterval> }>()
  const gate = new FetchGate<FetchKey>()

  function active(): LiveTopic[] {
    return LIVE_TOPICS.filter(t => (acquirers.get(t)?.size ?? 0) > 0)
  }

  function topic<T>(t: LiveTopic): ShallowRef<T | null> {
    return data[t] as ShallowRef<T | null>
  }

  function set(t: LiveTopic, v: unknown) {
    const at = Date.now()
    data[t].value = v
    lastMessageAt.value = at
    receivedAt.value = { ...receivedAt.value, [t]: at }
  }

  function startClock() {
    if (clockTimer)
      return
    now.value = Date.now()
    clockTimer = setInterval(() => (now.value = Date.now()), CLOCK_MS)
  }

  function stopClock() {
    if (clockTimer)
      clearInterval(clockTimer)
    clockTimer = undefined
  }

  const staleOf = new Map<LiveTopic, ComputedRef<boolean>>()
  /** the shown value of t is old (reconnecting, or no fresh value for 3 intervals) */
  function stale(t: LiveTopic): ComputedRef<boolean> {
    let c = staleOf.get(t)
    if (!c) {
      c = computed(() => topicStale({
        topic: t,
        mode: mode.value,
        receivedAt: receivedAt.value[t],
        now: Math.max(now.value, lastMessageAt.value),
        fallbackMs: fetchTimers.get(FETCH_OF[t])?.ms ?? fallbackDefaultMs(t),
      }))
      staleOf.set(t, c)
    }
    return c
  }

  // ---------------------------------------------------------------------------
  // socket
  // ---------------------------------------------------------------------------

  function send(msg: string) {
    if (ws && ws.readyState === WebSocket.OPEN && helloOk) {
      try {
        ws.send(msg)
      }
      catch {}
    }
  }

  function clearSocketTimers() {
    if (connectTimer)
      clearTimeout(connectTimer)
    if (pingTimer)
      clearInterval(pingTimer)
    connectTimer = undefined
    pingTimer = undefined
  }

  function connect() {
    if (ws || paused || !active().length)
      return
    if (typeof WebSocket === 'undefined') {
      enterHttp()
      return
    }
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = undefined
    }
    retryInMs.value = 0
    probing = inHttp
    if (!inHttp)
      mode.value = 'connecting'
    opened = false
    helloOk = false
    intentional = false
    let sock: WebSocket
    try {
      sock = new WebSocket(liveUrl(location))
    }
    catch {
      enterHttp()
      return
    }
    ws = sock
    connectTimer = setTimeout(() => {
      // a proxy that holds the upgrade forever counts as a failed handshake
      if (ws === sock && !helloOk) {
        try {
          sock.close()
        }
        catch {}
      }
    }, CONNECT_TIMEOUT_MS)
    sock.onopen = () => {
      if (ws !== sock)
        return
      opened = true
      openedAt = Date.now()
    }
    sock.onmessage = (ev: MessageEvent) => {
      if (ws !== sock)
        return
      onFrame(sock, ev.data)
    }
    sock.onclose = (ev: CloseEvent) => {
      if (ws !== sock)
        return
      onClose(ev.code)
    }
    // onerror is always followed by onclose
  }

  function onFrame(sock: WebSocket, raw: unknown) {
    const f = parseFrame(raw)
    lastMessageAt.value = Date.now()
    switch (f.kind) {
      case 'hello':
        if (!helloSupported(f.hello)) {
          // a server speaking another major version: stay on HTTP (and keep retrying slowly)
          intentional = true
          try {
            sock.close(CLOSE_NORMAL)
          }
          catch {}
          ws = null
          clearSocketTimers()
          enterHttp()
          return
        }
        helloOk = true
        everConnected.value = true
        failsBeforeOpen = 0
        if (connectTimer) {
          clearTimeout(connectTimer)
          connectTimer = undefined
        }
        leaveHttp()
        mode.value = 'ws'
        send(subMessage(active()))
        pingTimer = setInterval(() => {
          if (Date.now() - lastMessageAt.value > STALE_MS) {
            // no frame (not even our pong) for too long: the socket is dead
            try {
              sock.close(4000, 'stale')
            }
            catch {}
            return
          }
          send('{"op":"ping"}')
        }, APP_PING_MS)
        return
      case 'topic':
        if (active().includes(f.topic))
          set(f.topic, f.data)
        return
      case 'error':
        if (import.meta.env.DEV)
          console.warn('[live]', f.code, f.message, f.topic ?? '')
        return
      default:
    }
  }

  function onClose(code: number) {
    const wasOpen = opened && helloOk
    const openMs = wasOpen ? Date.now() - openedAt : 0
    const wasIntentional = intentional
    const wasProbe = probing
    ws = null
    opened = false
    helloOk = false
    probing = false
    clearSocketTimers()
    const d = decideOnClose({ code, opened: wasOpen, openMs, failsBeforeOpen, attempt, intentional: wasIntentional, everOpened: everConnected.value })
    failsBeforeOpen = d.failsBeforeOpen
    attempt = d.attempt
    switch (d.next.action) {
      case 'unauthorized':
        stopAll()
        mode.value = 'idle'
        notifyUnauthorized()
        return
      case 'stop':
        if (!inHttp)
          mode.value = paused || !active().length ? 'idle' : mode.value
        return
      case 'fallback':
        enterHttp()
        return
      case 'reconnect':
        if (wasProbe && !wasOpen) {
          // the 60 s probe from http mode failed again: stay on HTTP
          failsBeforeOpen = 0
          scheduleProbe()
          return
        }
        if (inHttp) {
          scheduleProbe()
          return
        }
        if (!active().length || paused) {
          mode.value = 'idle'
          return
        }
        mode.value = 'connecting'
        retryInMs.value = d.next.delayMs
        reconnectTimer = setTimeout(() => {
          reconnectTimer = undefined
          connect()
        }, d.next.delayMs)
    }
  }

  function closeSocket() {
    if (reconnectTimer) {
      clearTimeout(reconnectTimer)
      reconnectTimer = undefined
    }
    retryInMs.value = 0
    clearSocketTimers()
    const s = ws
    if (s) {
      intentional = true
      ws = null
      opened = false
      helloOk = false
      try {
        s.close(CLOSE_NORMAL)
      }
      catch {}
    }
  }

  // ---------------------------------------------------------------------------
  // HTTP fallback
  // ---------------------------------------------------------------------------

  function enterHttp() {
    if (paused || !active().length) {
      mode.value = 'idle'
      return
    }
    inHttp = true
    mode.value = 'http'
    retryInMs.value = 0
    syncFetchers(true)
    scheduleProbe()
  }

  function leaveHttp() {
    inHttp = false
    httpFailing.value = false
    gate.reset()
    if (probeTimer) {
      clearTimeout(probeTimer)
      probeTimer = undefined
    }
    for (const f of fetchTimers.values())
      clearInterval(f.timer)
    fetchTimers.clear()
  }

  function scheduleProbe() {
    if (probeTimer)
      clearTimeout(probeTimer)
    probeTimer = setTimeout(() => {
      probeTimer = undefined
      if (inHttp && !paused && active().length && typeof WebSocket !== 'undefined')
        connect()
    }, WS_RETRY_MS)
  }

  function fetchPlan(key: FetchKey): { ms: number, fast: boolean } | null {
    const topics = LIVE_TOPICS.filter(t => FETCH_OF[t] === key && (acquirers.get(t)?.size ?? 0) > 0)
    if (!topics.length)
      return null
    const all = topics.flatMap(t => [...acquirers.get(t)!])
    const fast = all.some(a => a.fast)
    const def = Math.min(...topics.map(t => fallbackDefaultMs(t, fast)))
    return { ms: shortestInterval(all.map(a => a.fallbackMs), def), fast }
  }

  async function fetchOnce(key: FetchKey, fast: boolean) {
    // one request per endpoint at a time: a slow link must not stack them up (each ?fast=1
    // also renews the server's fast lease), and a late answer must not replace a newer one
    const tok = gate.begin(key)
    if (!tok)
      return
    let apply: () => void
    try {
      switch (key) {
        case 'devices': {
          const r = await devicesApi.activity(fast ? { fast: true } : undefined)
          apply = () => set('devices', r)
          break
        }
        case 'traffic': {
          const r = await trafficApi.live(fast ? { fast: true } : undefined)
          apply = () => {
            if (r?.gateway)
              set('gateway', r.gateway)
            if (r?.nodes)
              set('nodes', r.nodes)
          }
          break
        }
        case 'host': {
          const r = await trafficApi.host()
          apply = () => set('host', r)
          break
        }
        case 'failover': {
          const r = await failoverApi.status()
          apply = () => set('failover', r)
          break
        }
        case 'alerts': {
          const r = (await alertsApi.list()) ?? []
          apply = () => set('alerts', { alerts: r })
          break
        }
        case 'servers': {
          // v0.33: GET /api/servers/status answers both topics; v0.33: with ?live=1 (someone is looking)
          const r = await serversApi.status()
          apply = () => {
            set('servers', { servers: r?.servers ?? {} })
            if (r?.ping)
              set('serverPing', { ping: r.ping })
          }
          break
        }
      }
    }
    catch {
      // keep the last known value (older servers lack some endpoints); stale(t) marks it old
      if (gate.end(tok) && inHttp)
        httpFailing.value = true
      return
    }
    if (!gate.end(tok) || !inHttp)
      return
    httpFailing.value = false
    apply()
  }

  /** (re)start / stop the fallback timers to match the acquirers; `kick` fetches right away */
  function syncFetchers(kick: boolean, only?: FetchKey) {
    if (!inHttp || paused)
      return
    const keys: readonly FetchKey[] = only ? [only] : FETCH_KEYS
    for (const key of keys) {
      const plan = fetchPlan(key)
      const cur = fetchTimers.get(key)
      if (!plan) {
        if (cur) {
          clearInterval(cur.timer)
          fetchTimers.delete(key)
        }
        continue
      }
      if (cur && cur.ms === plan.ms && cur.fast === plan.fast) {
        if (kick)
          void fetchOnce(key, plan.fast)
        continue
      }
      if (cur)
        clearInterval(cur.timer)
      const timer = setInterval(() => void fetchOnce(key, plan.fast), plan.ms)
      fetchTimers.set(key, { ms: plan.ms, fast: plan.fast, timer })
      if (kick || !cur)
        void fetchOnce(key, plan.fast)
    }
  }

  // ---------------------------------------------------------------------------
  // visibility (once, centrally)
  // ---------------------------------------------------------------------------

  function onVisibility() {
    if (document.visibilityState === 'hidden') {
      if (!hiddenTimer) {
        hiddenTimer = setTimeout(() => {
          hiddenTimer = undefined
          pause()
        }, HIDDEN_CLOSE_MS)
      }
      return
    }
    if (hiddenTimer) {
      clearTimeout(hiddenTimer)
      hiddenTimer = undefined
    }
    if (paused)
      resume()
  }

  function pause() {
    paused = true
    gate.reset()
    closeSocket()
    for (const f of fetchTimers.values())
      clearInterval(f.timer)
    fetchTimers.clear()
    if (probeTimer) {
      clearTimeout(probeTimer)
      probeTimer = undefined
    }
    if (!inHttp)
      mode.value = 'idle'
  }

  function resume() {
    paused = false
    if (!active().length)
      return
    attempt = 0
    if (inHttp) {
      syncFetchers(true)
      // try the socket again right away: maybe the proxy was fixed meanwhile
      connect()
      return
    }
    connect()
  }

  function bindVisibility() {
    if (visibilityBound || typeof document === 'undefined')
      return
    visibilityBound = true
    document.addEventListener('visibilitychange', onVisibility)
    if (document.visibilityState === 'hidden')
      paused = true
  }

  function stopAll() {
    closeSocket()
    leaveHttp()
    stopClock()
    if (hiddenTimer) {
      clearTimeout(hiddenTimer)
      hiddenTimer = undefined
    }
  }

  // ---------------------------------------------------------------------------
  // public API
  // ---------------------------------------------------------------------------

  /** refcounted interest in a topic; call the returned function to release it */
  function acquire(t: LiveTopic, opts: AcquireOptions = {}): () => void {
    bindVisibility()
    startClock()
    const entry: Acquirer = { fallbackMs: opts.fallbackMs, fast: !!opts.fast }
    let bucket = acquirers.get(t)
    if (!bucket) {
      bucket = new Set()
      acquirers.set(t, bucket)
    }
    const first = bucket.size === 0
    bucket.add(entry)
    if (inHttp) {
      syncFetchers(first, FETCH_OF[t])
    }
    else if (ws && helloOk) {
      if (first)
        send(subMessage([t]))
    }
    else if (!ws && !reconnectTimer) {
      connect()
    }
    let released = false
    return () => {
      if (released)
        return
      released = true
      const s = acquirers.get(t)
      if (!s)
        return
      s.delete(entry)
      if (s.size === 0) {
        acquirers.delete(t)
        if (ws && helloOk)
          send(unsubMessage([t]))
      }
      if (!active().length) {
        stopAll()
        inHttp = false
        mode.value = 'idle'
        return
      }
      if (inHttp)
        syncFetchers(false, FETCH_OF[t])
    }
  }

  /** fresh data for a topic now: a fallback fetch, or unsub+sub (the server re-sends its snapshot) */
  function refresh(t: LiveTopic) {
    if (!(acquirers.get(t)?.size))
      return
    if (inHttp) {
      const plan = fetchPlan(FETCH_OF[t])
      if (plan)
        void fetchOnce(FETCH_OF[t], plan.fast)
      return
    }
    if (ws && helloOk) {
      send(unsubMessage([t]))
      send(subMessage([t]))
    }
  }

  return { mode, lastMessageAt, retryInMs, everConnected, httpFailing, receivedAt, topic, stale, acquire, refresh }
})
