import type { OutboundObject } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  defaultNodeName,
  emptyOutboundForm,
  formSupport,
  formToOutbound,
  outboundFormProblem,
  outboundToForm,
  parseOutboundJson,
  unknownKeys,
} from '../src/utils/outboundForm.ts'

function roundTrip(o: OutboundObject): OutboundObject {
  return formToOutbound(outboundToForm(o), o)
}

test('socks / http round-trip, optional auth', () => {
  const socks = { type: 'socks', server: '1.2.3.4', server_port: 1080, version: '5' }
  assert.equal(formSupport(socks), 'full')
  assert.deepEqual(roundTrip(socks), socks)
  const http = { type: 'http', server: 'p.example.com', server_port: 8080, username: 'u', password: 'p' }
  assert.deepEqual(roundTrip(http), http)
  const f = outboundToForm(http)
  f.username = ''
  f.password = ''
  assert.deepEqual(formToOutbound(f, http), { type: 'http', server: 'p.example.com', server_port: 8080 })
})

test('shadowsocks round-trip', () => {
  const ss = { type: 'shadowsocks', server: 'ss.example.com', server_port: 8388, method: 'aes-256-gcm', password: 'pw' }
  assert.equal(formSupport(ss), 'full')
  assert.deepEqual(roundTrip(ss), ss)
})

test('vmess with ws + tls round-trip', () => {
  const vm = {
    type: 'vmess',
    server: 'v.example.com',
    server_port: 443,
    uuid: 'b831381d-6324-4d53-ad4f-8cda48b30811',
    security: 'auto',
    alter_id: 0,
    transport: { type: 'ws', path: '/ray', headers: { Host: 'cdn.example.com' } },
    tls: { enabled: true, server_name: 'cdn.example.com' },
  }
  assert.equal(formSupport(vm), 'full')
  const out = roundTrip(vm)
  // alter_id 0 is dropped (it is the default); everything else is identical
  const { alter_id: _a, ...rest } = vm
  assert.deepEqual(out, rest)
})

test('vless reality + grpc round-trip keeps utls', () => {
  const vl = {
    type: 'vless',
    server: '5.6.7.8',
    server_port: 443,
    uuid: 'b831381d-6324-4d53-ad4f-8cda48b30811',
    flow: 'xtls-rprx-vision',
    transport: { type: 'grpc', service_name: 'grpc' },
    tls: { enabled: true, server_name: 'www.apple.com', utls: { enabled: true, fingerprint: 'safari' }, reality: { enabled: true, public_key: 'PUB', short_id: 'ab' } },
  }
  assert.equal(formSupport(vl), 'full')
  assert.deepEqual(roundTrip(vl), vl)
})

test('new vless reality from the form adds utls', () => {
  const f = { ...emptyOutboundForm('vless'), server: 'x.example.com', port: 443, uuid: 'b831381d-6324-4d53-ad4f-8cda48b30811', reality: true, publicKey: 'K', sni: 'www.apple.com' }
  const o = formToOutbound(f)
  assert.deepEqual(o.tls, { enabled: true, server_name: 'www.apple.com', reality: { enabled: true, public_key: 'K' }, utls: { enabled: true, fingerprint: 'chrome' } })
  assert.equal('transport' in o, false)
})

test('trojan / hysteria2 always use tls', () => {
  const tj = { type: 'trojan', server: 't.example.com', server_port: 443, password: 'pw', tls: { enabled: true, server_name: 't.example.com', insecure: true } }
  assert.deepEqual(roundTrip(tj), tj)
  const f = { ...emptyOutboundForm('hysteria2'), server: 'h.example.com', port: 443, password: 'pw', upMbps: 50, downMbps: 200 }
  assert.deepEqual(formToOutbound(f), { type: 'hysteria2', server: 'h.example.com', server_port: 443, password: 'pw', up_mbps: 50, down_mbps: 200, tls: { enabled: true } })
})

test('unknown keys are preserved and reported', () => {
  const o = {
    type: 'trojan',
    server: 't.example.com',
    server_port: 443,
    password: 'pw',
    multiplex: { enabled: true },
    tls: { enabled: true, alpn: ['h2'] },
  }
  assert.equal(formSupport(o), 'partial')
  assert.deepEqual(unknownKeys(o), ['multiplex', 'tls.alpn'])
  const f = outboundToForm(o)
  f.password = 'new'
  f.sni = 'sni.example.com'
  const out = formToOutbound(f, o)
  assert.deepEqual(out, { ...o, password: 'new', tls: { enabled: true, alpn: ['h2'], server_name: 'sni.example.com' } })
})

test('switching protocol drops the old protocol keys', () => {
  const o = { type: 'trojan', server: 't.example.com', server_port: 443, password: 'pw', multiplex: { enabled: true } }
  const f = outboundToForm(o)
  f.type = 'socks'
  f.password = ''
  assert.deepEqual(formToOutbound(f, o), { type: 'socks', server: 't.example.com', server_port: 443 })
})

test('unsupported types / transports open as JSON', () => {
  assert.equal(formSupport({ type: 'tuic', server: 'x', server_port: 1 }), 'none')
  assert.equal(formSupport({ type: 'vmess', server: 'x', server_port: 1, uuid: 'u', transport: { type: 'httpupgrade' } }), 'none')
  assert.equal(formSupport(null), 'none')
})

test('outboundFormProblem', () => {
  const f = emptyOutboundForm('vmess')
  assert.equal(outboundFormProblem(f), '请填写服务器地址')
  f.server = 'http://x'
  assert.match(outboundFormProblem(f), /不要带/)
  f.server = 'x.example.com'
  assert.match(outboundFormProblem(f), /端口/)
  f.port = 443
  assert.equal(outboundFormProblem(f), '请填写 UUID')
  f.uuid = 'nope'
  assert.match(outboundFormProblem(f), /UUID 格式/)
  f.uuid = 'b831381d-6324-4d53-ad4f-8cda48b30811'
  assert.equal(outboundFormProblem(f), '')
  assert.equal(outboundFormProblem({ ...emptyOutboundForm('socks'), server: 'a', port: 1 }), '')
  assert.equal(outboundFormProblem({ ...emptyOutboundForm('trojan'), server: 'a', port: 1 }), '请填写密码')
})

test('parseOutboundJson / defaultNodeName', () => {
  assert.equal(parseOutboundJson('[]').ok, false)
  assert.deepEqual(parseOutboundJson('{"type":"socks"}'), { ok: true, value: { type: 'socks' } })
  const tag = parseOutboundJson('{"type":"socks","tag":"x"}')
  assert.equal(tag.ok, false)
  assert.equal(parseOutboundJson('{').ok, false)
  assert.equal(defaultNodeName({ type: 'vless', server: ' 1.2.3.4 ', port: 443 }), 'VLESS 1.2.3.4:443')
  assert.equal(defaultNodeName({ type: 'socks', server: '', port: null }), 'SOCKS5')
})
