// v0.16 实时推送: protocol parsing, reconnect / fallback policy, fallback intervals.
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  BACKOFF_MAX_MS,
  backoffMs,
  CLOSE_POLICY,
  CLOSE_UNAUTHORIZED,
  decideOnClose,
  fallbackDefaultMs,
  FetchGate,
  helloSupported,
  isLiveTopic,
  LIVE_TOPICS,
  liveIndicatorView,
  liveUrl,
  parseFrame,
  shortestInterval,
  STABLE_OPEN_MS,
  subMessage,
  topicStale,
  unsubMessage,
} from '../src/utils/live.ts'

const mid = () => 0.5 // no jitter

test('backoff doubles from 1 s and caps at 30 s', () => {
  assert.deepEqual([0, 1, 2, 3, 4, 5, 6, 20].map(a => backoffMs(a, mid)), [1000, 2000, 4000, 8000, 16000, 30000, 30000, 30000])
  assert.equal(backoffMs(-3, mid), 1000)
  assert.equal(backoffMs(Number.NaN, mid), 1000)
})

test('backoff jitter stays within ±20 %', () => {
  assert.equal(backoffMs(2, () => 0), 3200)
  assert.equal(backoffMs(2, () => 0.999999), 4800)
  for (let i = 0; i < 50; i++) {
    const v = backoffMs(10)
    assert.ok(v >= BACKOFF_MAX_MS * 0.8 && v <= BACKOFF_MAX_MS * 1.2)
  }
})

test('liveUrl follows the page scheme and host', () => {
  assert.equal(liveUrl({ protocol: 'http:', host: '10.0.0.2:8080' }), 'ws://10.0.0.2:8080/api/live')
  assert.equal(liveUrl({ protocol: 'https:', host: 'sy.example.com' }), 'wss://sy.example.com/api/live')
})

test('parseFrame: hello with defaults and topic filtering', () => {
  const f = parseFrame(JSON.stringify({ t: 'hello', at: 'x', data: { v: 1, topics: ['devices', 'bogus', 'host'] } }))
  assert.equal(f.kind, 'hello')
  if (f.kind !== 'hello')
    return
  assert.deepEqual(f.hello.topics, ['devices', 'host'])
  assert.equal(f.hello.heartbeatSec, 25)
  assert.equal(f.hello.fastIntervalSec, 2)
  assert.equal(f.hello.slowIntervalSec, 10)
  assert.ok(helloSupported(f.hello))
  assert.ok(!helloSupported({ ...f.hello, v: 2 }))
})

test('parseFrame: topic frames, errors, pong', () => {
  const d = parseFrame('{"t":"devices","at":"2026-11-30T00:00:00Z","data":{"available":true,"devices":{}}}')
  assert.deepEqual(d, { kind: 'topic', topic: 'devices', at: '2026-11-30T00:00:00Z', data: { available: true, devices: {} } })
  assert.deepEqual(parseFrame('{"t":"error","at":"","data":{"code":"unknown_topic","message":"no","topic":"x"}}'), { kind: 'error', code: 'unknown_topic', message: 'no', topic: 'x' })
  assert.deepEqual(parseFrame('{"t":"pong"}'), { kind: 'pong' })
})

test('parseFrame: junk never throws', () => {
  for (const raw of [undefined, 42, '', 'not json', '[]', 'null', '{"t":"nope","data":{}}', '{"t":"gateway"}', '{"t":"gateway","data":5}', '{"t":"hello","data":{}}'])
    assert.equal(parseFrame(raw).kind, 'invalid', String(raw))
})

test('sub / unsub messages', () => {
  assert.equal(subMessage(['devices', 'gateway']), '{"op":"sub","topics":["devices","gateway"]}')
  assert.equal(unsubMessage(['host']), '{"op":"unsub","topics":["host"]}')
  assert.ok(isLiveTopic('alerts'))
  assert.ok(!isLiveTopic('status'))
})

const base = { code: 1006, opened: false, openMs: 0, failsBeforeOpen: 0, attempt: 0, intentional: false }

test('close policy: two failed handshakes in a row → HTTP fallback', () => {
  const a = decideOnClose(base, mid)
  assert.equal(a.next.action, 'reconnect')
  assert.equal(a.failsBeforeOpen, 1)
  const b = decideOnClose({ ...base, failsBeforeOpen: a.failsBeforeOpen, attempt: a.attempt }, mid)
  assert.equal(b.next.action, 'fallback')
})

test('close policy: drops after a stable open reset the backoff, short ones grow it', () => {
  const stable = decideOnClose({ ...base, opened: true, openMs: STABLE_OPEN_MS, attempt: 5 }, mid)
  assert.deepEqual(stable.next, { action: 'reconnect', delayMs: 1000, attempt: 0 })
  assert.equal(stable.attempt, 1)
  assert.equal(stable.failsBeforeOpen, 0)
  const flappy = decideOnClose({ ...base, opened: true, openMs: 500, attempt: 3 }, mid)
  assert.deepEqual(flappy.next, { action: 'reconnect', delayMs: 8000, attempt: 3 })
  assert.equal(flappy.attempt, 4)
})

test('close policy: 4401 → login, 1008 → HTTP, intentional → stop', () => {
  assert.equal(decideOnClose({ ...base, code: CLOSE_UNAUTHORIZED, opened: true }).next.action, 'unauthorized')
  assert.equal(decideOnClose({ ...base, code: CLOSE_POLICY, opened: true }).next.action, 'fallback')
  assert.equal(decideOnClose({ ...base, code: 1000, intentional: true }).next.action, 'stop')
})

test('fallback intervals: defaults and the shortest acquirer wins', () => {
  assert.equal(fallbackDefaultMs('devices'), 10_000)
  assert.equal(fallbackDefaultMs('devices', true), 2000)
  assert.equal(fallbackDefaultMs('gateway'), 4000)
  assert.equal(fallbackDefaultMs('host'), 30_000)
  assert.equal(fallbackDefaultMs('failover'), 15_000)
  assert.equal(fallbackDefaultMs('alerts'), 60_000)
  // v0.33: 我的服务器 — one GET /api/servers/status every 3 s serves both topics
  assert.equal(fallbackDefaultMs('servers'), 3000)
  assert.equal(fallbackDefaultMs('serverPing'), 3000)
  assert.equal(shortestInterval([undefined, 10_000, 2000], 9999), 2000)
  assert.equal(shortestInterval([undefined, 0, -1, Number.NaN, 100], 15_000), 15_000)
  assert.equal(shortestInterval([], 4000), 4000)
})

// Review: a short outage of a socket that worked must not be mistaken for a proxy without
// WebSocket (it used to switch to HTTP polling for 60 s and blame the reverse proxy).
test('close policy: once a socket worked, failed handshakes keep reconnecting', () => {
  let fails = 0
  let attempt = 0
  // the open socket drops (server restart), then the server stays away for several attempts
  let d = decideOnClose({ ...base, opened: true, openMs: 60_000, everOpened: true }, mid)
  for (let i = 0; i < 6; i++) {
    assert.equal(d.next.action, 'reconnect', `attempt ${i}`)
    fails = d.failsBeforeOpen
    attempt = d.attempt
    d = decideOnClose({ ...base, failsBeforeOpen: fails, attempt, everOpened: true }, mid)
  }
  assert.equal(d.next.action, 'reconnect')
  // backoff still grows
  assert.ok(d.next.action === 'reconnect' && d.next.delayMs >= 16_000)
  // a proxy that never upgraded: still falls back after two
  const a = decideOnClose({ ...base, everOpened: false }, mid)
  assert.equal(decideOnClose({ ...base, failsBeforeOpen: a.failsBeforeOpen, attempt: a.attempt, everOpened: false }, mid).next.action, 'fallback')
  // the server refusing what we send still falls back
  assert.equal(decideOnClose({ ...base, code: CLOSE_POLICY, everOpened: true }).next.action, 'fallback')
})

// Review: the first handshake is not a reconnect, and failing HTTP refreshes are not 「轮询」.
test('indicator: connecting vs reconnecting, polling vs failing', () => {
  assert.equal(liveIndicatorView('connecting', false)?.label, '连接中…')
  assert.ok(!liveIndicatorView('connecting', false)?.tip.includes('断开'))
  assert.equal(liveIndicatorView('connecting', false)?.tone, 'neutral')
  assert.equal(liveIndicatorView('connecting', true)?.label, '重连中…')
  assert.equal(liveIndicatorView('connecting', true)?.tone, 'warn')
  assert.equal(liveIndicatorView('ws', true)?.label, '实时')
  assert.equal(liveIndicatorView('http', false)?.label, '轮询')
  assert.equal(liveIndicatorView('http', false, true)?.label, '连不上')
  assert.equal(liveIndicatorView('http', false, true)?.tone, 'warn')
  assert.equal(liveIndicatorView('idle', true), null)
})

// Review: frozen numbers must be marked, not shown as current.
test('staleness: reconnecting, failing refreshes and quiet sockets', () => {
  const now = 1_000_000
  const s = (o: Partial<Parameters<typeof topicStale>[0]>) =>
    topicStale({ topic: 'gateway', mode: 'ws', receivedAt: now - 1000, now, fallbackMs: 4000, ...o })
  assert.equal(s({}), false)
  assert.equal(s({ receivedAt: 0, mode: 'connecting' }), false, 'nothing shown yet: not stale')
  assert.equal(s({ mode: 'connecting' }), true, 'reconnecting: whatever is shown is old')
  assert.equal(s({ mode: 'connecting', topic: 'failover' }), true)
  assert.equal(s({ receivedAt: now - 9000 }), false)
  assert.equal(s({ receivedAt: now - 11_000 }), true, 'socket quiet for 5 polls')
  assert.equal(s({ mode: 'http', receivedAt: now - 11_000 }), false, 'http every 4 s: 12 s allowed')
  assert.equal(s({ mode: 'http', receivedAt: now - 13_000 }), true, 'http requests failing')
  assert.equal(s({ topic: 'host', receivedAt: now - 25_000 }), false)
  assert.equal(s({ topic: 'host', receivedAt: now - 31_000 }), true)
  assert.equal(s({ topic: 'alerts', receivedAt: now - 3_600_000 }), false, 'change-only topics do not age')
  assert.equal(s({ mode: 'idle', receivedAt: now - 3_600_000 }), false)
  // v0.33: servers is pushed at least every 5 s (stale after 15 s); serverPing only changes
  assert.equal(s({ topic: 'servers', receivedAt: now - 14_000 }), false)
  assert.equal(s({ topic: 'servers', receivedAt: now - 16_000 }), true)
  assert.equal(s({ topic: 'serverPing', receivedAt: now - 3_600_000 }), false)
  assert.equal(s({ topic: 'serverPing', mode: 'connecting' }), true)
})

// v0.33: 我的服务器 is pushed (topics servers / serverPing), no page lease polled every 3 s
test('v0.33 topics: servers and serverPing are live topics', () => {
  assert.ok(LIVE_TOPICS.includes('servers') && LIVE_TOPICS.includes('serverPing'))
  // the existing topics keep their order
  assert.deepEqual(LIVE_TOPICS.slice(0, 6), ['devices', 'gateway', 'nodes', 'failover', 'host', 'alerts'])
  assert.ok(isLiveTopic('serverPing'))
  const f = parseFrame(JSON.stringify({ t: 'servers', at: 'x', data: { servers: { 3: { online: true } } } }))
  assert.equal(f.kind, 'topic')
  assert.ok(f.kind === 'topic' && f.topic === 'servers')
  const g = parseFrame(JSON.stringify({ t: 'serverPing', at: 'x', data: { ping: {} } }))
  assert.ok(g.kind === 'topic' && g.topic === 'serverPing')
  assert.equal(parseFrame(JSON.stringify({ t: 'hello', at: 'x', data: { v: 1, topics: ['servers', 'serverPing'] } })).kind, 'hello')
})

// Review: the HTTP fallback must not stack requests on a slow link, nor let a late answer win.
test('fetch gate: one request per key, late answers dropped after a reset', () => {
  const g = new FetchGate<string>()
  const a = g.begin('devices')
  assert.ok(a)
  assert.equal(g.begin('devices'), null, 'second request while one is in flight')
  const t = g.begin('traffic')
  assert.ok(t, 'other keys are independent')
  assert.equal(g.end(a!), true)
  const b = g.begin('devices')
  assert.ok(b, 'free again after the answer')
  g.reset() // left HTTP mode / paused
  assert.equal(g.end(b!), false, 'answer from before the reset is dropped')
  assert.equal(g.end(t!), false)
  const c = g.begin('devices')
  assert.ok(c, 'a reset frees the keys')
  assert.equal(g.end(c!), true)
})
