import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { followOutside, protocolsSnapshot, protocolsUpdateBody, sectionFromQuery, serverDeployLabel, serverDetailLocation, serverJobTitle, serverTestMessage, serverTestOk } from '../src/utils/serverDetail.ts'

const exitInbound = [{ key: 'a' }] as any

test('server page: card actions open the right section', () => {
  assert.deepEqual(serverDetailLocation(7), { name: 'server', params: { id: '7' }, query: {} })
  assert.deepEqual(serverDetailLocation(7, 'info').query, { section: 'info' })
  assert.deepEqual(serverDetailLocation(7, 'share').query, { section: 'protocols' })
  assert.deepEqual(serverDetailLocation(7, 'protocols').query, { section: 'protocols', edit: 'protocols' })
  assert.deepEqual(serverDetailLocation(7, 'nodes').query, { section: 'relay', pick: 'nodes' })
  assert.equal(sectionFromQuery('info'), 'info')
  assert.equal(sectionFromQuery(['relay']), 'relay')
  assert.equal(sectionFromQuery('jobs'), null)
  assert.equal(sectionFromQuery(undefined), null)
})

test('server page: deploy button and job titles', () => {
  assert.equal(serverDeployLabel({ deployedAt: '', inbounds: exitInbound } as any), '继续部署')
  assert.equal(serverDeployLabel({ deployedAt: '', inbounds: [] } as any), '部署')
  assert.equal(serverDeployLabel({ deployedAt: 'x', pendingDeploy: true, upgradeAvailable: true } as any), '立即部署')
  assert.equal(serverDeployLabel({ deployedAt: 'x', upgradeAvailable: true } as any), '升级')
  assert.equal(serverDeployLabel({ deployedAt: 'x' } as any), '重新部署')
  assert.equal(serverJobTitle({ deployedAt: 'x' } as any, 'uninstall'), '卸载服务')
  assert.equal(serverJobTitle({ deployedAt: 'x' } as any, 'deploy', true), '接管旧安装')
  assert.equal(serverJobTitle({ deployedAt: '' } as any, 'deploy'), '部署')
  assert.equal(serverJobTitle({ deployedAt: 'x', pendingDeploy: true } as any, 'deploy'), '部署改动')
})

test('server page: 检测 message', () => {
  const tcpOk = { ok: true, error: '' }
  const tcpBad = { ok: false, error: 'refused' }
  const delay = { ok: false, error: 'timeout', latencyMs: 0 } as any
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ delayMs: 10 }, { delayMs: 20 }] } as any), { type: 'success', text: '服务器正常：2/2 个协议可用' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [{ delayMs: 10 }, { delayMs: -1 }] } as any), { type: 'warning', text: '部分可用：1/2 个协议可用' })
  assert.deepEqual(serverTestMessage({ tcp: tcpBad, delay, inbounds: [{ delayMs: -1, error: 'eof' }] } as any), { type: 'error', text: '连不上：eof' })
  assert.deepEqual(serverTestMessage({ tcp: tcpBad, delay, inbounds: [] } as any), { type: 'error', text: '连不上中转机：refused' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay: { ok: true, latencyMs: 88 }, inbounds: [] } as any), { type: 'success', text: '中转机正常：经中转 88 ms' })
  assert.deepEqual(serverTestMessage({ tcp: tcpOk, delay, inbounds: [] } as any), { type: 'warning', text: '端口可连接，但经中转测速失败：timeout' })
  assert.equal(serverTestOk({ tcp: tcpBad, inbounds: [{ delayMs: 5 }] } as any), true)
  assert.equal(serverTestOk({ tcp: tcpBad, inbounds: [{ delayMs: -1 }] } as any), false)
})

test('server page: protocols editor dirty snapshot', () => {
  const a = protocolsSnapshot([{ protocol: 'vless', port: 443 }], true, false)
  assert.equal(a, protocolsSnapshot([{ protocol: 'vless', port: 443 }], true, false))
  assert.notEqual(a, protocolsSnapshot([{ protocol: 'vless', port: 8443 }], true, false))
  assert.notEqual(a, protocolsSnapshot([{ protocol: 'vless', port: 443 }], false, false))
  assert.notEqual(a, protocolsSnapshot([], true, false))
})

test('server page: protocols editor never reverts the 设置 card', () => {
  const specs = [{ protocol: 'vless', port: 443 }] as any
  // 设置 card turned firewallAuto off meanwhile; the editor still holds the old value → not sent
  assert.deepEqual(protocolsUpdateBody(specs, false, false, { firewallAuto: false, exitAllowPrivate: false }), { inbounds: specs })
  // the user changed it in the editor → sent
  assert.deepEqual(protocolsUpdateBody(specs, true, true, { firewallAuto: false, exitAllowPrivate: false }), { inbounds: specs, firewallAuto: true, exitAllowPrivate: true })
  assert.deepEqual(protocolsUpdateBody(specs, true, false, {}), { inbounds: specs })
  // untouched editor value follows the outside change, a touched one stays
  assert.equal(followOutside(true, true, false), false)
  assert.equal(followOutside(false, true, false), false)
  assert.equal(followOutside(false, false, true), true)
  assert.equal(followOutside(true, false, true), true)
})

test('wiring: review fixes stay in place', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  // RelayEditModal: refs used by the immediate watch are declared before it (no TDZ on mount)
  const relayEdit = src('components/relays/RelayEditModal.vue')
  for (const v of ['promptOpen', 'promptError', 'promptCreds'])
    assert.ok(relayEdit.indexOf(`const ${v} =`) < relayEdit.indexOf('watch(open,'), v)
  // query-only navigations (按顺序 / 按分组) keep the scroll position
  assert.match(src('router/index.ts'), /to\.path === from\.path \? false/)
  // phones: no dropdown inside PageHeader's ⋯ popover
  const page = src('views/ServerDetailView.vue')
  assert.match(page, /<a-dropdown v-if="!mobile"/)
  assert.match(page, /skip-text="取消"/)
})
