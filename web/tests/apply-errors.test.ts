import assert from 'node:assert/strict'
import { test } from 'node:test'
import { APPLY_ACTION_LABELS, mapApplyError, stripNoise } from '../src/utils/applyErrors.ts'

test('rule-set download failures', () => {
  const raw = 'WARN deprecated: legacy dns\nstart service: initialize rule-set[geosite-cn]: download https://github.com/x/geosite-cn.srs: context canceled'
  const m = mapApplyError(raw)
  assert.equal(m.title, '规则集下载失败：服务器连不上 GitHub')
  assert.deepEqual(m.actions, ['mirror', 'retry', 'proxyAll'])
  assert.equal(m.raw, raw)
  assert.match(m.reason!, /^start service/)
})

test('clash api timeout', () => {
  assert.equal(mapApplyError('sing-box did not answer within 10s').title, '代理服务没能启动')
  assert.deepEqual(mapApplyError('Clash API unreachable').actions, ['retry', 'logs'])
})

test('port in use parses the port', () => {
  const m = mapApplyError('start inbound/mixed[proxy]: listen tcp 0.0.0.0:1080: bind: address already in use')
  assert.equal(m.title, '端口 1080 被其他程序占用')
  assert.deepEqual(m.actions, ['port'])
  assert.equal(mapApplyError('bind: address already in use').title, '端口被其他程序占用')
})

test('tun permission', () => {
  assert.equal(mapApplyError('configure tun interface: permission denied').title, '旁路由需要 root 权限')
  assert.equal(mapApplyError('nft: Operation not permitted; permission denied').title, '旁路由需要 root 权限')
})

test('fallback and noise stripping', () => {
  const m = mapApplyError('INFO started\nsomething odd happened')
  assert.equal(m.title, '配置没有生效')
  assert.deepEqual(m.actions, ['retry'])
  assert.equal(m.reason, 'something odd happened')
  assert.equal(stripNoise('DEBUG x\nWARN y\n  info z\nreal'), 'real')
  assert.equal(mapApplyError('').title, '配置没有生效')
  assert.equal(APPLY_ACTION_LABELS.mirror, '开启下载加速')
})
