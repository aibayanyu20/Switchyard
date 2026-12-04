import type { InboundInput, NatPort } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { assignNatPorts, formatNatPorts, natMappings, NAT_ACME_PORT_PROBLEM, NAT_ACME_PROBLEM, natOpenPortsAlert, natPortProblems, natPortsTextProblem, natRelayProblem, natRows, natRowsText, natUdpText, parseNatPorts, pastedNatRows, swapNatRows } from '../src/utils/natPorts.ts'
import { emptySshForm, natPortsOf, relayDisplayAddress, sshFormProblem } from '../src/utils/relay.ts'

const list = (...p: [number, number][]): NatPort[] => p.map(([a, b]) => ({ public: a, local: b }))
const spec = (protocol: string, port = 0, extra = {}): InboundInput => ({ protocol, port, ...extra }) as InboundInput

test('parseNatPorts / formatNatPorts', () => {
  assert.equal(parseNatPorts('30001-30010').ports.length, 10)
  assert.deepEqual(parseNatPorts(' 30001：443，30002 -> 8443\n30003 - 30004').ports, list([30001, 443], [30002, 8443], [30003, 30003], [30004, 30004]))
  assert.deepEqual(parseNatPorts('30001-30002:40001-40002').ports, list([30001, 40001], [30002, 40002]))
  assert.deepEqual(parseNatPorts(''), { ports: [], problem: '' })
  for (const [bad, why] of [['abc', /看不懂/], ['0', /1-65535/], ['70000', /1-65535/], ['30010-30001', /小的端口/], ['30001-30003:1-2', /数量不一样/],
    ['1-2:5', /数量不一样/], ['30001,30001', /外网端口 30001 重复/], ['30001:80,30002:80', /内网端口 80 重复/], ['1-2000', /最多 1000/], ['1:2:3', /看不懂/]] as const)
    assert.match(parseNatPorts(bad).problem, why, bad)
  for (const t of ['30001-30010', '30001:443, 30002-30005', '30001-30002:40001-40002'])
    assert.equal(formatNatPorts(parseNatPorts(t).ports), t)
  assert.equal(natPortsTextProblem('', 22), '请填写服务商给你的可用端口')
  assert.match(natPortsTextProblem('30000:22', 30000), /只有 SSH 端口/)
  assert.equal(natPortsTextProblem('30000:22,30001', 30000), '')
})

test('the groups of the form', () => {
  const rows = natRows('10066:26727, 2096:26780, 30001-30003')
  assert.deepEqual(rows, [{ public: '10066', local: '26727' }, { public: '2096', local: '26780' }, { public: '30001-30003', local: '30001-30003' }])
  assert.equal(natRowsText(rows), '10066:26727, 2096:26780, 30001-30003')
  assert.equal(natRowsText(swapNatRows(rows)), '26727:10066, 26780:2096, 30001-30003')
  // an empty 内网端口 = the same as outside, also after the swap
  assert.equal(natRowsText(swapNatRows([{ public: '30001', local: '' }, { public: '', local: '' }])), '30001')
  assert.match(parseNatPorts(natRowsText([{ public: '', local: '443' }])).problem, /内网端口 443 还没有填对应的外网端口/)
  assert.deepEqual(natRows(''), [])
  // unfinished or wrong lists survive leaving the step
  for (const t of [':443, 30001', '30001, 30001', '30001:80, 30002:80', 'abc', '300011:22'])
    assert.equal(natRowsText(natRows(t)), t)
  // nothing is dropped or read as another group
  const typed = (pub: string, local = '') => parseNatPorts(natRowsText([{ public: pub, local }]))
  assert.deepEqual(typed('80:81').ports, list([80, 81]))
  assert.match(typed('30001a').problem, /看不懂/)
  assert.match(typed('80,81', '90').problem, /看不懂/)
  assert.match(typed('80', '90,91').problem, /看不懂/)
  assert.match(typed('80', '90:91').problem, /看不懂/)
  assert.match(natOpenPortsAlert('外网 10066 → 内网 26727（TCP）'), /内外网对调/)
  assert.match(natOpenPortsAlert('外网 30001 → 内网 30001（TCP）、外网 30002 → 内网 443（UDP）'), /内外网对调/)
  assert.doesNotMatch(natOpenPortsAlert('外网 30001 → 内网 30001（TCP）'), /内外网对调/)
})

test('pasted lists', () => {
  const t = (s: string) => {
    const r = pastedNatRows(s)
    return r && natRowsText(r)
  }
  for (const one of ['', '30001', ' 30001-30010 ', '40001~40010', '40001 – 40010', '外网26727 内网10066', '26727/10066', 'tcp'])
    assert.equal(t(one), null, one)
  assert.equal(t('26727:10066, 26780->2096'), '26727:10066, 26780:2096')
  assert.equal(t('26727\t10066\r\n26780\t2096\n'), '26727:10066, 26780:2096')
  assert.equal(t('TCP\t26727\t10066\nUDP\t26780\t2096'), '26727:10066, 26780:2096')
  assert.equal(t('26727\t10066\tTCP+UDP\n26780\t2096\tUDP'), '26727:10066, 26780:2096')
  assert.equal(t('tcp 30001->30443'), '30001:30443')
  assert.equal(t('26727:10066/tcp'), '26727:10066')
  assert.equal(t('30001 30002'), '30001-30002')
  // several lines are never glued together, also when something is wrong
  assert.equal(t('30001:443\n30002:443'), '30001:443, 30002:443')
})

test('assignNatPorts mirrors the server', () => {
  const ports = list([30000, 22], [30001, 443], [30002, 30002], [30003, 30003])
  const specs = [spec('vless', 8443), spec('hysteria2')]
  // the same result as TestNATAssignPorts (Go)
  assert.deepEqual(assignNatPorts(specs, { ports, sshPort: 30000, roleRelay: true }), { ports: [443, 30003], relayPort: 30002 })
  // chosen ports stay
  assert.deepEqual(assignNatPorts([spec('vless', 30003), spec('hysteria2')], { ports, sshPort: 30000 }).ports, [30003, 443])
  // TCP and UDP share the last port, a third one does not fit
  const one = list([30001, 30001])
  assert.deepEqual(assignNatPorts([spec('vless'), spec('hysteria2'), spec('shadowsocks')], { ports: one, sshPort: 22 }).ports, [30001, 30001, 0])
  // certificates need 443 → 443
  const acme = spec('trojan', 0, { tlsMode: 'acme', security: 'tls' })
  assert.deepEqual(assignNatPorts([spec('vless'), acme], { ports: list([443, 443], [30001, 30001]), sshPort: 22 }).ports, [30001, 443])
  assert.deepEqual(assignNatPorts([acme], { ports, sshPort: 30000 }).ports, [0])
  // one that held another port moves to 443, unless another TCP protocol is there
  const held = { ...acme, port: 30001 }
  assert.deepEqual(assignNatPorts([held], { ports: list([443, 443], [30001, 30001]), sshPort: 22 }).ports, [443])
  assert.deepEqual(assignNatPorts([held, spec('vless', 443)], { ports: list([443, 443], [30001, 30001]), sshPort: 22 }).ports, [30001, 443])
  assert.equal(natPortProblems([held], [''], { ports: list([443, 443], [30001, 30001]), sshPort: 22 })[0], NAT_ACME_PORT_PROBLEM)
})

test('natPortProblems', () => {
  const ports = list([30000, 22], [30001, 443], [30002, 30002])
  const p = (specs: InboundInput[], extra = {}) => natPortProblems(specs, specs.map(s => s.protocol), { ports, sshPort: 30000, ...extra })
  assert.deepEqual(p([spec('vless', 443), spec('hysteria2', 30002)]), ['', ''])
  assert.match(p([spec('vless')])[0]!, /不够用/)
  assert.match(p([spec('vless', 8443)])[0]!, /不在可用端口/)
  assert.match(p([spec('vless', 22)])[0]!, /不在可用端口/)
  assert.match(p([spec('vless', 443), spec('trojan', 443)])[1]!, /冲突/)
  assert.match(p([spec('vless', 30002)], { roleRelay: true, relayPort: 30002 })[0]!, /中转/)
  assert.equal(p([spec('trojan', 443, { tlsMode: 'acme', security: 'tls' })])[0], NAT_ACME_PROBLEM)
  assert.equal(natRelayProblem({ ports, sshPort: 30000, roleRelay: true, relayPort: 30002 }), '')
  assert.match(natRelayProblem({ ports, sshPort: 30000, roleRelay: true }), /不够用/)
  assert.match(natRelayProblem({ ports: ports.slice(0, 2), sshPort: 30000, roleRelay: true }), /1024/)
})

test('natMappings marks the UDP ports', () => {
  const rows = natMappings(list([30001, 443], [30002, 8002], [30003, 8003]), {
    roleRelay: true,
    listenPort: 8003,
    inbounds: [{ port: 443, protocol: 'vless', name: 'Reality' }, { port: 443, protocol: 'hysteria2', name: 'Hy2' }, { port: 8002, protocol: 'trojan', name: 'Trojan' }],
  })
  assert.deepEqual(rows.map(r => [r.public, r.local, r.tcp, r.udp, r.names.join()]), [
    [30003, 8003, true, true, '中转'],
    [30001, 443, true, true, 'Reality,Hy2'],
    [30002, 8002, true, false, 'Trojan'],
  ])
  assert.equal(natUdpText(rows), '这些外网端口要加 UDP 映射：30003、30001')
  assert.equal(natUdpText(rows.slice(2)), '')
})

test('the login form and addresses', () => {
  const f = { ...emptySshForm(), host: 'nat.example.com', password: 'x', nat: true }
  assert.match(sshFormProblem(f), /可用端口/)
  assert.equal(sshFormProblem({ ...f, natText: '30001-30010' }), '')
  assert.equal(natPortsOf({ nat: false, natText: '30001' }).length, 0)
  assert.equal(relayDisplayAddress({ host: 'nat.example.com', serverAddress: '', listenPort: 8001, publicListenPort: 30001 }), 'nat.example.com:30001')
})
