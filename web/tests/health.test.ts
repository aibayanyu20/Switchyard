import assert from 'node:assert/strict'
import { test } from 'node:test'
import { computeHealth } from '../src/utils/health.ts'

const sb = (running: boolean, available = true) => ({ available, version: '1.14.6', running, pid: 1, startedAt: null, lastError: '' })
const ver = (status: string, error = '', id = 3) => ({ id, reason: 'x', status: status as 'applied', error, createdAt: '' })

test('unknown without status', () => {
  assert.deepEqual(computeHealth(null), { level: 'unknown', title: '状态未知', issues: [] })
})

test('ok when running and applied; absent fields ignored', () => {
  assert.equal(computeHealth({ singbox: sb(true), lastVersion: ver('applied') }).level, 'ok')
  assert.equal(computeHealth({ singbox: sb(true), lastVersion: ver('skipped') }).title, '一切正常')
  assert.equal(computeHealth({}).level, 'ok')
  assert.equal(computeHealth({ singbox: sb(true), proxy: { listening: true } }).level, 'ok')
})

test('not running is bad with restart', () => {
  const h = computeHealth({ singbox: sb(false), lastVersion: ver('start_failed', 'did not answer within 5s') })
  assert.equal(h.level, 'bad')
  assert.equal(h.title, '代理服务没在运行')
  assert.equal(h.issues[0]!.actions[0]!.key, 'restart')
  assert.equal(h.issues[1]!.title, '配置没有生效：代理服务没能启动')
})

test('failed apply maps the error; a newer session apply wins', () => {
  const h = computeHealth({ singbox: sb(true), lastVersion: ver('check_failed', 'download geosite-cn.srs failed') })
  assert.equal(h.level, 'bad')
  assert.equal(h.title, '配置没有生效：规则集下载失败：服务器连不上 GitHub')
  assert.deepEqual(h.issues[0]!.actions.map(a => a.key), ['mirror', 'retry', 'proxyAll'])
  const fixed = computeHealth({ singbox: sb(true), lastVersion: ver('check_failed', 'x', 3) }, { ok: true, status: 'applied', error: '', versionId: 4 })
  assert.equal(fixed.level, 'ok')
  const older = computeHealth({ singbox: sb(true), lastVersion: ver('check_failed', 'x', 5) }, { ok: true, status: 'applied', error: '', versionId: 4 })
  assert.equal(older.level, 'bad')
})

test('a change that waits for a rule set is a warning and goes away once applied', () => {
  const wait = { ok: false, status: 'start_failed' as const, held: true, error: '规则集「geosite:x」还没有下载到本机（https://github.com/x.srs，…）', versionId: 4 }
  const off = { requested: true, active: false, error: '旁路由还没有开启' }
  for (const h of [
    computeHealth({ singbox: sb(true), lastVersion: ver('applied') }, wait),
    computeHealth({ singbox: sb(true), lastVersion: { ...ver('start_failed', wait.error, 4), held: true } }), // after a reload
  ]) {
    assert.equal(h.level, 'warn')
    assert.equal(h.title, '改动已保存，规则集下载好后自动生效')
    assert.equal(h.issues[0]!.detail, wait.error)
    assert.deepEqual(h.issues[0]!.actions.map(a => a.key), ['mirror', 'retry'])
  }
  // applied by itself: this page's own result is the older one now
  const gateway = { enabled: true, active: true, error: '', lanInterface: '', lanCidrs: [], serverIp: '' }
  assert.equal(computeHealth({ singbox: sb(true), lastVersion: ver('applied', '', 5), gateway }, { ...wait, gateway: off }).level, 'ok')
})

test('proxy not listening and all nodes dead', () => {
  const h = computeHealth({ singbox: sb(true), proxy: { listening: false, port: 1080 } }, null, {
    nodes: [{ enabled: true, latencyMs: -1 }, { enabled: false, latencyMs: 20 }],
  })
  assert.equal(h.level, 'bad')
  assert.equal(h.title, '有 2 个问题')
  assert.equal(h.issues[0]!.title, '代理端口 1080 没在监听')
  assert.equal(h.issues[1]!.title, '所有节点都连不上')
  assert.equal(h.issues[1]!.level, 'warn')
  const warn = computeHealth({ singbox: sb(true) }, null, { nodes: [{ enabled: true, latencyMs: -1 }] })
  assert.equal(warn.level, 'warn')
  assert.equal(computeHealth({ singbox: sb(true) }, null, { nodes: [{ enabled: true, latencyMs: -1 }, { enabled: true, latencyMs: null }] }).level, 'ok')
})

test('gateway requested but inactive warns', () => {
  const h = computeHealth({ singbox: sb(true), gateway: { enabled: true, active: false, error: '需要 root', lanInterface: '', lanCidrs: [], serverIp: '' } })
  assert.equal(h.level, 'warn')
  assert.equal(h.issues[0]!.id, 'gateway')
})
