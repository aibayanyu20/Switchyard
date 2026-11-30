import assert from 'node:assert/strict'
import { test } from 'node:test'
import { KILL_SWITCH_HINT, killSwitchCanRetry, killSwitchStatus } from '../src/utils/gateway.ts'

const ks = (wanted: boolean, active: boolean, error = '') => ({ killSwitch: { wanted, active, error, lanCidrs: ['192.168.1.0/24'] } })

test('killSwitchStatus: active / not active', () => {
  assert.deepEqual(killSwitchStatus({ enabled: true, killSwitch: true }, ks(true, true)), { tone: 'ok', label: '已生效', detail: '' })
  const r = killSwitchStatus({ enabled: true, killSwitch: true }, ks(true, false, '没有找到 nft 命令'))
  assert.equal(r.tone, 'warn')
  assert.equal(r.label, '没有生效')
  assert.equal(r.detail, '没有找到 nft 命令')
  assert.equal(killSwitchStatus({ enabled: true }, ks(true, false)).detail, '等待下一次应用配置')
  // installed earlier but the last re-install failed
  assert.equal(killSwitchStatus({ enabled: true }, ks(true, true, 'nft 执行失败')).tone, 'warn')
})

test('killSwitchStatus: absent switch = on', () => {
  assert.equal(killSwitchStatus({ enabled: true }, ks(true, true)).label, '已生效')
})

test('killSwitchStatus: off / gateway off / old server', () => {
  assert.equal(killSwitchStatus({ enabled: true, killSwitch: false }, ks(false, false)).label, '已关闭')
  assert.match(killSwitchStatus({ enabled: true, killSwitch: false }, ks(false, false)).detail, /直接连出去/)
  assert.deepEqual(killSwitchStatus({ enabled: false, killSwitch: true }, ks(false, false)), { tone: 'off', label: '未生效', detail: '开启旁路由后生效' })
  assert.deepEqual(killSwitchStatus({ enabled: true }, {}), { tone: 'off', label: '', detail: '' })
  assert.equal(killSwitchStatus(null, null).tone, 'off')
  // removal failed: LAN still blocked
  const r = killSwitchStatus({ enabled: false }, ks(false, true, '关闭断网保护失败：nft 执行失败'))
  assert.equal(r.tone, 'warn')
  assert.equal(r.label, '没有关闭')
})

test('killSwitchCanRetry: 重试 whenever wanted but not (fully) active, or removal failed', () => {
  const retry = (s: Parameters<typeof killSwitchStatus>[0], st: Parameters<typeof killSwitchStatus>[1]) => killSwitchCanRetry(killSwitchStatus(s, st))
  // nft missing → install nftables → 重试 re-applies (no unrelated apply needed)
  assert.equal(retry({ enabled: true }, ks(true, false, '没有找到 nft 命令')), true)
  assert.equal(retry({ enabled: true }, ks(true, false)), true)
  assert.equal(retry({ enabled: true }, ks(true, true, 'nft 执行失败')), true)
  assert.equal(retry({ enabled: false }, ks(false, true, '关闭断网保护失败')), true)
  assert.equal(retry({ enabled: true }, ks(true, true)), false)
  assert.equal(retry({ enabled: true, killSwitch: false }, ks(false, false)), false)
  assert.equal(retry({ enabled: false }, ks(false, false)), false)
  assert.equal(retry({ enabled: true }, {}), false)
})

test('KILL_SWITCH_HINT wording', () => {
  assert.equal(KILL_SWITCH_HINT, 'Switchyard 重启、升级或异常退出时，局域网设备会断网而不是直接连出去')
})
