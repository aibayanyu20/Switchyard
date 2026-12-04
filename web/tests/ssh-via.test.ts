import type { Relay } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { emptySshForm } from '../src/utils/relay.ts'
import { SSH_DIRECT_LABEL, SSH_VIA_RELAY_NOTE, sshViaLost, sshViaOffer, sshViaOptions, sshViaUnreachable, sshViaUnusable, sshViaUsers } from '../src/utils/sshVia.ts'

function server(id: number, name: string, extra: Partial<Relay> = {}): Relay {
  return { id, name, host: `10.0.0.${id}`, sshPort: 22, hasCredentials: true, hostKeyFingerprint: 'SHA256:x', sshViaId: null, status: 'ready', roleRelay: true, inbounds: [], ...extra } as Relay
}
const exitOnly = { roleRelay: false, inbounds: [{ key: 'a' }] as any }
const self = { host: 'nat.example.com', sshPort: 30022 }

test('sshViaUnusable mirrors the backend reasons', () => {
  assert.equal(sshViaUnusable(server(1, 'a')), '')
  assert.equal(sshViaUnusable(server(1, 'a', { hasCredentials: false })), '没有保存 SSH 凭据')
  assert.equal(sshViaUnusable(server(1, 'a', { hostKeyFingerprint: '' })), '还没有确认主机指纹')
  assert.match(sshViaUnusable(server(1, 'a', { sshViaId: 2 })), /别的服务器/)
})

test('sshViaOptions: direct first, unusable disabled, the machine itself left out', () => {
  const list = [server(1, '东京'), server(2, '大阪', { hasCredentials: false }), server(3, '首尔', { sshViaId: 1 }), server(4, '自己', { host: 'NAT.example.com', sshPort: 30022 })]
  const o = sshViaOptions(list, self)
  assert.deepEqual(o.map(x => [x.label, x.value, x.disabled]), [[SSH_DIRECT_LABEL, 0, false], ['经由 东京', 1, false], ['经由 大阪', 2, true], ['经由 首尔', 3, true]])
  assert.ok(o[2]!.hint && o[3]!.hint)
  // same address, other SSH port = another machine (NAT); its own record is left out by id
  assert.deepEqual(sshViaOptions(list, { ...self, sshPort: 30023 }).map(x => x.value), [0, 1, 2, 3, 4])
  assert.deepEqual(sshViaOptions(list, { ...self, sshPort: 30023, id: 4 }).map(x => x.value), [0, 1, 2, 3])
  // the current choice stays listed, with what is wrong with it
  const cur = sshViaOptions(list, self, 4).at(-1)!
  assert.deepEqual([cur.value, cur.disabled], [4, false])
  assert.match(cur.hint, /自己/)
  assert.equal(sshViaOptions(list, self, 2)[2]!.disabled, false)
})

test('sshViaUsers names the servers connected through one', () => {
  const list = [server(1, '东京'), server(2, '大阪', { sshViaId: 1 }), server(3, '首尔', { sshViaId: 2 })]
  assert.deepEqual(sshViaUsers(list, 1), ['大阪'])
  assert.deepEqual(sshViaUsers(list, 3), [])
})

test('sshViaOffer: only after a direct failure to reach the machine; relay role first, then ready', () => {
  const fail = { code: 'ssh_dns', via: 0 }
  const list = [server(1, '出口', exitOnly), server(2, '旧中转', { status: 'unreachable' }), server(3, '中转'), server(4, '没凭据', { hasCredentials: false })]
  assert.equal(sshViaOffer(fail, list, self)?.id, 3)
  assert.equal(sshViaOffer(fail, list.slice(0, 2), self)?.id, 2)
  assert.equal(sshViaOffer(fail, [server(5, 'x', { ...exitOnly, status: 'failed' }), list[0]!], self)?.id, 1)
  assert.equal(sshViaOffer({ code: 'ssh_timeout', via: 0 }, list, self)?.id, 3)
  assert.equal(sshViaOffer({ code: 'ssh_refused', via: 0 }, list, self)?.id, 3)
  assert.equal(sshViaOffer({ code: 'ssh_auth', via: 0 }, list, self), null)
  assert.equal(sshViaOffer({ code: 'ssh_dns', via: 3 }, list, self), null)
  assert.equal(sshViaOffer(null, list, self), null)
  assert.equal(sshViaOffer(fail, [list[3]!], self), null)
  assert.equal(sshViaOffer(fail, [list[2]!], { ...self, id: 3 }), null)
})

test('sshViaUnreachable: an exit needs a relay, a relay must be reachable from home', () => {
  const exit = server(1, 'NAT', { ...exitOnly, sshViaId: 2 })
  assert.equal(sshViaUnreachable({ ...exit, sshViaId: null }, null), '')
  assert.equal(sshViaUnreachable({ ...exit, viaRelayId: 2 }, server(2, '东京')), '')
  assert.match(sshViaUnreachable(exit, server(2, '东京')), /选「东京」/)
  assert.match(sshViaUnreachable(exit, server(2, '东京', exitOnly)), /先到「东京」.*中转功能/)
  assert.match(sshViaUnreachable(exit, null), /选一台中转机/)
  assert.equal(sshViaUnreachable(server(1, '入口', { sshViaId: 2 }), server(2, '东京')), SSH_VIA_RELAY_NOTE)
})

test('sshViaLost: the edits that drop the saved login or the fingerprint', () => {
  const r = server(1, '东京', { sshUser: 'root', authType: 'password' })
  const form = { host: r.host, sshPort: 22, sshUser: 'root', authType: 'password' as const, saveCredentials: true }
  assert.equal(sshViaLost(r, form, false), false)
  assert.equal(sshViaLost(r, form, true), false)
  assert.equal(sshViaLost(r, { ...form, saveCredentials: false }, false), true)
  assert.equal(sshViaLost(r, { ...form, sshUser: 'admin' }, false), true)
  assert.equal(sshViaLost(r, { ...form, sshUser: 'admin' }, true), false)
  assert.equal(sshViaLost(r, { ...form, authType: 'key' }, false), true)
  // another machine: its fingerprint has to be trusted first
  assert.equal(sshViaLost(r, { ...form, sshPort: 2222 }, true), true)
})

test('wiring: every probe / create / update body of the wizards carries 连接方式', () => {
  assert.equal(emptySshForm().sshViaId, 0)
  const src = (f: string) => readFileSync(new URL(`../src/components/${f}`, import.meta.url), 'utf8')
  // sshBody (all probes), the new entry relay, the exit server
  assert.equal(src('servers/AddServerWizard.vue').match(/sshViaId: r?f\.sshViaId \|\| null/g)?.length, 3)
  assert.equal(src('relays/AddRelayWizard.vue').match(/sshViaId: (via|f\.sshViaId) \|\| null/g)?.length, 2)
  assert.match(src('relays/RelayEditModal.vue'), /if \(model\.sshViaId !== \(r\.sshViaId \?\? 0\)\)/)
})
