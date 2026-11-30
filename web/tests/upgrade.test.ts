import type { UpgradeStatus } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checkOutcome, compareVersions, HELPER_DOWN_TEXT, isReleaseVersion, phaseText, RESTART_TIMEOUT_MS, RUNNING_TIMEOUT_MS, startProgress, stepProgress, upgradeStateText, WAITING_TIMEOUT_MS } from '../src/utils/upgrade.ts'

test('compareVersions: semver order', () => {
  const order = ['v0.9.0', 'v0.10.0-alpha', 'v0.10.0-alpha.1', 'v0.10.0-alpha.beta', 'v0.10.0-beta.2', 'v0.10.0-beta.11', 'v0.10.0-rc.1', 'v0.10.0', '0.10.1', 'v1.0.0']
  for (let i = 0; i + 1 < order.length; i++) {
    assert.equal(compareVersions(order[i]!, order[i + 1]!), -1, `${order[i]} < ${order[i + 1]}`)
    assert.equal(compareVersions(order[i + 1]!, order[i]!), 1)
    assert.equal(compareVersions(order[i]!, order[i]!), 0)
  }
})

test('compareVersions: dev and git describe builds are not comparable', () => {
  for (const v of ['dev', 'v0.12.0-3-gabc1234', 'v0.12.0-3-gabc1234-dirty', 'v0.12.0-dirty', '']) {
    assert.equal(isReleaseVersion(v), false, v)
    assert.equal(compareVersions(v, 'v0.13.0'), null, v)
  }
  assert.equal(isReleaseVersion('v0.13.0-rc.1'), true)
})

test('checkOutcome', () => {
  const base = { newer: true, comparable: true, mode: 'panel' as const, command: '', assetOk: true }
  assert.deepEqual(checkOutcome(base), { kind: 'upgrade' })
  assert.deepEqual(checkOutcome({ ...base, newer: false }), { kind: 'latest' })
  assert.deepEqual(checkOutcome({ ...base, comparable: false, newer: false }), { kind: 'dev' })
  assert.deepEqual(checkOutcome({ ...base, assetOk: false }), { kind: 'no-package' })
  const docker = checkOutcome({ ...base, mode: 'docker', command: 'docker compose pull && docker compose up -d' })
  assert.equal(docker.kind, 'command')
  assert.match(docker.kind === 'command' ? docker.hint : '', /拉取新镜像/)
  const legacy = checkOutcome({ ...base, mode: 'systemd-legacy', command: 'curl … --upgrade' })
  assert.match(legacy.kind === 'command' ? legacy.hint : '', /先在服务器上运行一次这条命令，以后就能在面板里一键升级/)
  assert.equal(upgradeStateText('rolled_back'), '新版本没能启动，已自动回滚')
})

function status(p: Partial<UpgradeStatus>): UpgradeStatus {
  return { state: '', from: '', to: '', error: '', at: '', pending: false, log: '', mode: 'panel', current: 'v0.12.0', ...p }
}

test('stepProgress: the happy path with a restart', () => {
  const old = status({ state: 'failed', to: 'v0.11.0', at: '2026-11-01T00:00:00Z', error: 'old failure' })
  let s = startProgress('v0.13.0', old)
  // the old failure is not this run's
  s = stepProgress(s, { ok: true, status: { ...old, pending: true } }, 0)
  assert.equal(s.phase, 'waiting')
  s = stepProgress(s, { ok: true, status: status({ state: 'running', to: 'v0.13.0', at: '2026-11-30T03:00:00Z', log: '==> 下载' }) }, 2000)
  assert.equal(s.phase, 'running')
  assert.equal(s.log, '==> 下载')
  s = stepProgress(s, { ok: false, unauthorized: false }, 4000)
  assert.equal(s.phase, 'restarting')
  assert.equal(phaseText(s), '正在重启…')
  s = stepProgress(s, { ok: false, unauthorized: false }, 30_000)
  assert.equal(s.phase, 'restarting')
  assert.equal(s.downSince, 4000)
  s = stepProgress(s, { ok: true, status: status({ state: 'done', to: 'v0.13.0', at: '2026-11-30T03:01:00Z', current: 'v0.13.0' }) }, 32_000)
  assert.equal(s.phase, 'done')
  assert.equal(phaseText(s), '已升级到 v0.13.0')
  // final: further polls change nothing
  assert.equal(stepProgress(s, { ok: false, unauthorized: false }, 40_000), s)
})

test('stepProgress: sessions are gone after the restart', () => {
  let s = startProgress('v0.13.0', null)
  s = stepProgress(s, { ok: false, unauthorized: false }, 0)
  s = stepProgress(s, { ok: false, unauthorized: true }, 10_000)
  assert.equal(s.phase, 'relogin')
})

test('stepProgress: failure, rollback and timeout', () => {
  const start = startProgress('v0.13.0', status({}))
  const failed = stepProgress(start, { ok: true, status: status({ state: 'failed', to: 'v0.13.0', at: '2026-11-30T03:00:00Z', error: 'sha256 校验失败', log: '错误 sha256 校验失败' }) }, 0)
  assert.equal(failed.phase, 'failed')
  assert.equal(failed.error, 'sha256 校验失败')
  assert.match(failed.log, /校验失败/)
  const rolled = stepProgress({ ...start, phase: 'restarting', downSince: 0 }, { ok: true, status: status({ state: 'rolled_back', to: 'v0.13.0', at: '2026-11-30T03:00:00Z' }) }, 5000)
  assert.equal(rolled.phase, 'failed')
  assert.equal(rolled.error, '新版本没能启动，已自动回滚')
  let s = stepProgress(start, { ok: false, unauthorized: false }, 1000)
  s = stepProgress(s, { ok: false, unauthorized: false }, 1000 + RESTART_TIMEOUT_MS + 1)
  assert.equal(s.phase, 'timeout')
})

test('stepProgress: never stuck forever', () => {
  const start = startProgress('v0.13.0', status({}))
  // the helper never picks the request up
  let s = stepProgress(start, { ok: true, status: status({ pending: true }) }, 0)
  assert.equal(s.phase, 'waiting')
  s = stepProgress(s, { ok: true, status: status({ pending: true }) }, WAITING_TIMEOUT_MS + 1)
  assert.equal(s.phase, 'failed')
  assert.equal(s.error, HELPER_DOWN_TEXT)
  // the server already says it is stuck
  const stuck = stepProgress(start, { ok: true, status: status({ pending: true, stuck: true }) }, 0)
  assert.equal(stuck.phase, 'failed')
  // a helper that hangs while "running"
  let r = stepProgress(start, { ok: true, status: status({ state: 'running', at: '2026-11-30T03:00:00Z' }) }, 0)
  assert.equal(r.phase, 'running')
  r = stepProgress(r, { ok: true, status: status({ state: 'running', at: '2026-11-30T03:00:00Z' }) }, RUNNING_TIMEOUT_MS + 1)
  assert.equal(r.phase, 'timeout')
  assert.match(phaseText(r), /journalctl -u switchyard-upgrade/)
  // a 401 is only "restarted", not success
  assert.doesNotMatch(phaseText({ ...start, phase: 'relogin' }), /升级完成/)
})
