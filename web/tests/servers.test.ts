import type { CatalogEntry, ServerPortState } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  addExtraBody,
  extraRelayChoices,
  MAX_VIA_EXTRAS,
  primaryViaOptions,
  relayRouteBody,
  removeExtraBody,
  viaExtraHint,
  viaRelaysLabel,
  viaUsersOf,
  viaUsersText,
  keepDirectHint,
  subPortsRecheckNote,
  subForwardRows,
  catalogIdOf,
  defaultSelection,
  formatPorts,
  hasRelayRole,
  inboundLabel,
  inboundsOkText,
  isExitServer,
  isSiteHost,
  l4Of,
  l4Text,
  optionLabel,
  paramVisible,
  portBusyText,
  portProblems,
  portStateLines,
  portCheckSummary,
  failureLabel,
  securityGroupAlert,
  timeoutLike,
  udpOnlyHint,
  serverDeployUsable,
  serverDisplayAddress,
  serverErrorHelp,
  serverPortSet,
  serverRoleChip,
  serverRoleChips,
  SHARE_NO_LINK,
  shareWarnings,
  specFromEntry,
  specProblems,
  toInboundInput,
} from '../src/utils/servers.ts'

test('l4Of mirrors the Go catalog L4 sets', () => {
  assert.deepEqual(l4Of('vless'), { tcp: true, udp: false })
  assert.deepEqual(l4Of('snell'), { tcp: true, udp: false })
  assert.deepEqual(l4Of('hysteria2'), { tcp: false, udp: true })
  assert.deepEqual(l4Of('tuic'), { tcp: false, udp: true })
  assert.deepEqual(l4Of('shadowsocks'), { tcp: true, udp: true })
  assert.deepEqual(l4Of('mixed'), { tcp: true, udp: true })
  assert.deepEqual(l4Of('naive'), { tcp: true, udp: true })
  assert.equal(l4Text('hysteria'), 'UDP')
  assert.equal(l4Text('socks'), 'TCP+UDP')
})

test('port set merges per port, relay port first, skips auto ports', () => {
  const set = serverPortSet({
    roleRelay: true,
    listenPort: 31234,
    inbounds: [
      { protocol: 'vless', port: 443 },
      { protocol: 'hysteria2', port: 443 },
      { protocol: 'tuic', port: 0 },
    ],
  })
  assert.deepEqual(set, [
    { port: 31234, tcp: true, udp: true },
    { port: 443, tcp: true, udp: true },
  ])
  assert.equal(formatPorts(set), 'TCP/UDP 31234、TCP/UDP 443')
  assert.equal(formatPorts(serverPortSet({ inbounds: [{ protocol: 'vless', port: 443 }, { protocol: 'hysteria2', port: 8443 }] })), 'TCP 443、UDP 8443')
  // relay port ignored without the relay role
  assert.equal(serverPortSet({ roleRelay: false, listenPort: 5000, inbounds: [] }).length, 0)
})

test('security group text', () => {
  const t = securityGroupAlert('TCP 443、UDP 443')
  assert.ok(t.includes('放行：TCP 443、UDP 443。'))
  assert.ok(t.includes('Security Group'))
  assert.ok(t.includes('UDP 要单独放行'))
  assert.ok(t.includes('允许 HTTPS 流量'))
  // TCP only: no UDP notes; UDP off 443: no Google note
  assert.ok(!securityGroupAlert('TCP 443').includes('UDP'))
  const u = securityGroupAlert('TCP 443、UDP 4430')
  assert.ok(u.includes('UDP 要单独放行') && !u.includes('HTTPS'))
})

test('udpOnlyHint: failed UDP-only protocols only', () => {
  assert.equal(udpOnlyHint(['udp'], 443, false), '')
  assert.equal(udpOnlyHint(['tcp'], 443, true), '')
  assert.equal(udpOnlyHint(['tcp', 'udp'], 31000, true), '')
  assert.ok(udpOnlyHint(['udp'], 443, true).includes('UDP 443') && udpOnlyHint(['udp'], 443, true).includes('允许 HTTPS 流量'))
  const h = udpOnlyHint(['udp'], 31443, true)
  assert.ok(h.includes('UDP 31443') && !h.includes('HTTPS'))
  assert.ok(timeoutLike('') && timeoutLike('delay test "node-1": Timeout') && !timeoutLike('connection refused'))
})

test('portProblems: per-L4 conflicts, ssh and relay ports, range', () => {
  // vless tcp 443 + hysteria2 udp 443 is fine
  assert.deepEqual(portProblems([{ protocol: 'vless', port: 443 }, { protocol: 'hysteria2', port: 443 }]), ['', ''])
  // two tcp on 443 conflict
  const p = portProblems([{ protocol: 'vless', port: 443 }, { protocol: 'trojan', port: 443 }])
  assert.match(p[0]!, /TCP 443 和第 2 个协议冲突/)
  assert.match(portProblems([{ protocol: 'hysteria2', port: 443, name: 'Hysteria2' }, { protocol: 'tuic', port: 443, name: 'TUIC' }])[0]!, /UDP 443 和 TUIC 冲突/)
  assert.match(p[1]!, /第 1 个/)
  // ss (tcp+udp) vs tuic (udp) conflict on UDP
  assert.match(portProblems([{ protocol: 'shadowsocks', port: 9000 }, { protocol: 'tuic', port: 9000 }])[0]!, /UDP 9000/)
  // auto ports never conflict
  assert.deepEqual(portProblems([{ protocol: 'vless', port: 0 }, { protocol: 'trojan', port: 0 }]), ['', ''])
  assert.match(portProblems([{ protocol: 'vless', port: 22 }], { sshPort: 22 })[0]!, /SSH/)
  assert.match(portProblems([{ protocol: 'hysteria2', port: 31234 }], { relayPort: 31234 })[0]!, /中转/)
  assert.match(portProblems([{ protocol: 'vless', port: 70000 }])[0]!, /1-65535/)
})

test('port state lines and busy text', () => {
  const st: ServerPortState[] = [
    { port: 443, tcp: true, udp: true, busyTcp: false, busyUdp: true, ours: false },
    { port: 8443, tcp: true, udp: false, busyTcp: true, busyUdp: false, ours: true },
  ]
  assert.deepEqual(portStateLines(st), [
    { text: '443/TCP 可用', ok: true },
    { text: '443/UDP 已被其他程序占用', ok: false },
    { text: '8443/TCP 可用', ok: true },
  ])
  assert.equal(portBusyText(443, 'vless', st), '')
  assert.match(portBusyText(443, 'hysteria2', st), /UDP 443 已被其他程序占用/)
  assert.equal(portBusyText(8443, 'vless', st), '')
  assert.equal(portBusyText(0, 'vless', st), '')
  // a NEW server record: a port held by Switchyard's own service is not free
  assert.deepEqual(portStateLines(st, { oursFree: false })[2], { text: '8443/TCP 已被 Switchyard 自己的服务使用（继续部署会替换它）', ok: false })
  assert.match(portBusyText(8443, 'vless', st, { oursFree: false }), /Switchyard 自己的服务/)
  assert.deepEqual(portCheckSummary([{ port: 443, tcp: true, udp: true, busyTcp: false, busyUdp: false, ours: false }]), { text: '443/TCP、443/UDP 都空闲', ok: true })
  assert.equal(portCheckSummary([]), null)
  assert.equal(failureLabel('dial tcp 1.2.3.4:443: connect: connection refused'), '连接被拒绝')
  assert.equal(failureLabel('i/o timeout'), '超时')
  assert.equal(failureLabel(''), '连接失败')
})

const entry = (over: Partial<CatalogEntry>): CatalogEntry => ({
  id: 'x',
  protocol: 'vless',
  label: '',
  short: '',
  tags: [],
  reason: '',
  recommended: false,
  preselected: false,
  l4: ['tcp'],
  listenUDP: false,
  defaultPort: 0,
  preset: { protocol: 'vless', port: 0 },
  params: [],
  danger: false,
  available: true,
  shareable: true,
  ...over,
})

test('specFromEntry: preset clone, catalogId, auto port', () => {
  const e = entry({ id: 'vless-reality', defaultPort: 443, preset: { key: 'zz', protocol: 'vless', port: 443, security: 'reality', realityTarget: 'www.microsoft.com' } })
  const s = specFromEntry(e)
  assert.equal(s.catalogId, 'vless-reality')
  assert.equal(s.port, 443)
  assert.equal(s.portAuto, false)
  assert.equal(s.key, undefined)
  s.realityTarget = 'www.apple.com'
  assert.equal(e.preset.realityTarget, 'www.microsoft.com')
  const a = specFromEntry(entry({ id: 'tuic', preset: { protocol: 'tuic', port: 0 } }))
  assert.equal(a.port, 0)
  assert.equal(a.portAuto, true)
})

test('defaultSelection: preselected and available only', () => {
  assert.deepEqual(defaultSelection([
    entry({ id: 'vless-reality', preselected: true }),
    entry({ id: 'hysteria2', preselected: true }),
    entry({ id: 'naive', preselected: true, available: false }),
    entry({ id: 'ss2022' }),
  ]), ['vless-reality', 'hysteria2'])
})

test('catalogIdOf and inboundLabel', () => {
  assert.equal(catalogIdOf({ protocol: 'vless', security: 'reality', transport: 'tcp', flow: 'xtls-rprx-vision' }), 'vless-reality')
  assert.equal(catalogIdOf({ protocol: 'vless', security: 'tls', transport: 'ws' }), 'vless')
  assert.equal(catalogIdOf({ protocol: 'shadowsocks', method: '2022-blake3-aes-128-gcm' }), 'ss2022')
  assert.equal(catalogIdOf({ protocol: 'shadowsocks', method: 'aes-256-gcm' }), 'shadowsocks')
  assert.equal(catalogIdOf({ protocol: 'http', security: 'tls' }), 'https')
  assert.equal(catalogIdOf({ protocol: 'hysteria2' }), 'hysteria2')
  assert.equal(inboundLabel({ protocol: 'vless', security: 'reality' }), 'VLESS Reality')
  assert.equal(inboundLabel({ protocol: 'vmess', security: 'tls', transport: 'ws' }), 'VMess ws TLS')
  assert.equal(inboundLabel({ protocol: 'trojan', security: 'tls', transport: 'grpc' }), 'Trojan grpc')
  assert.equal(inboundLabel({ protocol: 'shadowsocks', method: '2022-blake3-aes-256-gcm' }), 'SS2022')
  assert.equal(inboundLabel({ protocol: 'http', security: 'tls' }), 'HTTPS')
})

test('paramVisible follows security / transport / tls mode', () => {
  assert.equal(paramVisible('flow', { protocol: 'vless', transport: 'tcp', security: 'reality' }), true)
  assert.equal(paramVisible('flow', { protocol: 'vless', transport: 'ws', security: 'tls' }), false)
  assert.equal(paramVisible('path', { transport: 'ws' }), true)
  assert.equal(paramVisible('path', { transport: 'grpc' }), false)
  assert.equal(paramVisible('serviceName', { transport: 'grpc' }), true)
  assert.equal(paramVisible('realityTarget', { protocol: 'anytls', security: 'tls' }), false)
  assert.equal(paramVisible('tlsMode', { protocol: 'vmess', security: 'none' }), false)
  assert.equal(paramVisible('tlsMode', { protocol: 'hysteria2', security: 'tls' }), true)
  assert.equal(paramVisible('domain', { protocol: 'trojan', security: 'tls', tlsMode: 'self' }), false)
  assert.equal(paramVisible('domain', { protocol: 'trojan', security: 'tls', tlsMode: 'acme' }), true)
  assert.equal(paramVisible('port', { protocol: 'socks' }), true)
})

test('specProblems', () => {
  assert.deepEqual(specProblems({ protocol: 'vless', security: 'reality', transport: 'tcp', flow: 'xtls-rprx-vision', realityTarget: 'www.microsoft.com' }), [])
  assert.equal(specProblems({ protocol: 'vless', security: 'tls', transport: 'ws', flow: 'xtls-rprx-vision' }).length, 1)
  assert.match(specProblems({ protocol: 'vmess', security: 'none', transport: 'grpc' })[0]!, /gRPC/)
  assert.match(specProblems({ protocol: 'vless', security: 'reality', realityTarget: '1.2.3.4' })[0]!, /不能是 IP/)
  assert.match(specProblems({ protocol: 'vless', security: 'tls', transport: 'ws', path: 'nope' })[0]!, /路径/)
  const acme = specProblems({ protocol: 'trojan', security: 'tls', tlsMode: 'acme', domain: '', acmeEmail: 'x' })
  assert.equal(acme.length, 2)
  assert.deepEqual(specProblems({ protocol: 'trojan', security: 'tls', tlsMode: 'acme', domain: 'vps.example.com', acmeEmail: 'me@example.com' }), [])
  assert.match(specProblems({ protocol: 'hysteria2', masquerade: 'http://x' })[0]!, /https/)
})

test('isSiteHost', () => {
  assert.equal(isSiteHost('www.microsoft.com'), true)
  assert.equal(isSiteHost('reality.e2e.test'), true)
  assert.equal(isSiteHost('1.1.1.1'), false)
  assert.equal(isSiteHost('localhost'), false)
  assert.equal(isSiteHost('a b.com'), false)
})

test('toInboundInput keeps spec fields only', () => {
  const v = { key: 'vless-reality', protocol: 'vless' as const, port: 443, security: 'reality' as const, label: 'VLESS Reality', nodeId: 3, nodeName: 'x', lastDelayMs: 20, l4: ['tcp'], realityPublicKey: 'pub', path: '' }
  assert.deepEqual(toInboundInput(v), { key: 'vless-reality', protocol: 'vless', port: 443, security: 'reality' })
})

test('roles, chips and address', () => {
  assert.equal(hasRelayRole({ roleRelay: undefined, inbounds: undefined }), true)
  assert.equal(hasRelayRole({ roleRelay: false, inbounds: [] }), true)
  const exit = { roleRelay: false, inbounds: [{ key: 'a', protocol: 'vless' as const, port: 443, label: '', nodeId: 1, nodeName: '', lastDelayMs: null, l4: ['tcp' as const] }] }
  assert.equal(hasRelayRole(exit), false)
  assert.equal(isExitServer(exit), true)
  assert.deepEqual(serverRoleChips(exit), ['出口 · 1 个协议'])
  assert.deepEqual(serverRoleChips({ ...exit, roleRelay: true }), ['出口 · 1 个协议', '中转'])
  // v0.31 the card / table merge them into one chip (one line, no uneven wrapping)
  assert.equal(serverRoleChip(exit), '出口 · 1 个协议')
  assert.equal(serverRoleChip({ ...exit, roleRelay: true }), '出口+中转 · 1 个协议')
  assert.equal(serverRoleChip({ ...exit, roleRelay: undefined }), '出口+中转 · 1 个协议')
  assert.equal(serverRoleChip({ roleRelay: true, inbounds: [] }), '中转')
  assert.equal(serverDisplayAddress({ host: '203.0.113.7', serverAddress: '', listenPort: 0, ...exit }), '203.0.113.7')
  assert.equal(serverDisplayAddress({ host: '203.0.113.7', serverAddress: '', listenPort: 31000, roleRelay: true, inbounds: [] }), '203.0.113.7:31000')
})

test('deploy results', () => {
  assert.equal(inboundsOkText([{ delayMs: 20 }, { delayMs: -1 }, { delayMs: 50 }]), '2/3 个协议可用')
  assert.equal(inboundsOkText([]), '')
  // UDP-only exit: tcpOk false but a delay passed
  assert.equal(serverDeployUsable({ tcpOk: false, inbounds: [{ delayMs: 30 }] }), true)
  assert.equal(serverDeployUsable({ tcpOk: false, inbounds: [{ delayMs: -1 }] }), false)
  assert.equal(serverDeployUsable({ tcpOk: true, inbounds: [] }), true)
  assert.equal(serverDeployUsable(null), false)
})

test('error help covers every server code', () => {
  for (const c of ['server_exists', 'inbound_in_use', 'relay_in_use', 'server_managed', 'unreachable_port', 'chain_unreachable', 'reality_target_unreachable', 'secrets_lost', 'not_relay'])
    assert.ok(serverErrorHelp(c), c)
  assert.equal(serverErrorHelp('nope'), '')
})

test('share warnings', () => {
  assert.deepEqual(shareWarnings([]), [SHARE_NO_LINK])
  assert.deepEqual(shareWarnings([{ kind: 'uri', text: 'vless://x', warning: 'w' }, { kind: 'uri', text: 'y', warning: 'w' }]), ['w'])
  assert.deepEqual(shareWarnings([{ kind: 'uri', text: 'ss://x' }]), [])
  assert.deepEqual(shareWarnings([], SHARE_NO_LINK), [SHARE_NO_LINK])
})

test('option labels', () => {
  assert.equal(optionLabel('tlsMode', 'self'), '自动（自签名，推荐）')
  assert.equal(optionLabel('method', 'aes-256-gcm'), 'aes-256-gcm（兼容旧客户端）')
  assert.equal(optionLabel('method', '2022-blake3-aes-128-gcm'), '2022-blake3-aes-128-gcm')
  assert.equal(optionLabel('obfs', ''), '不混淆')
})

test('转发端口 rows of a relay', () => {
  const exits: Record<number, { name: string, inbounds: any[] }> = { 5: { name: '家宽', inbounds: [{ key: 'tr', label: 'Trojan' }] } }
  const rows = subForwardRows({
    subFwd: [
      { exit: 5, key: 'tr', port: 20010, host: 'home.example.com', destPort: 443 },
      { exit: 5, key: 'hy', port: 0, host: 'home.example.com', destPort: 8443 },
      { exit: 9, key: 'x', port: 20011, host: '1.2.3.4', destPort: 1 },
    ],
    natPorts: [{ public: 30010, local: 20010 }],
  }, id => exits[id])
  assert.deepEqual(rows, [
    { tag: 'fwd-5-tr', port: 20010, publicPort: 30010, label: '家宽 · Trojan' },
    { tag: 'fwd-5-hy', port: 0, publicPort: 0, label: '家宽 · hy' },
    { tag: 'fwd-9-x', port: 20011, publicPort: 20011, label: '服务器 9 · x' },
  ])
  assert.deepEqual(subForwardRows({}, () => undefined), [])
})

test('保留直连节点: the text under the switch', () => {
  assert.match(keepDirectHint({}), /名字后面带「直连」.*手动选它.*自动选择仍然只用经由中转的节点/)
  assert.match(keepDirectHint({ keepDirect: true }), /不用重新部署/)
  assert.match(keepDirectHint({ keepDirect: false }), /只有经由中转的节点.*打开后/)
  // v0.30: the 节点 page has them too, applied at once
  assert.match(keepDirectHint({}), /「节点」页和订阅里.*改了立即生效/)
})

test('订阅中转 / 转发端口: opened ports are confirmed without a redeploy', () => {
  const rows = [{ port: 30001 }]
  assert.match(subPortsRecheckNote({ natPorts: [] }, rows), /放行后一分钟内会自动确认.*不用重新部署/)
  assert.doesNotMatch(subPortsRecheckNote({}, rows), /点「重新部署」/)
  assert.match(subPortsRecheckNote({ natPorts: [{ public: 40000, local: 30000 }] }, rows), /^上面这些端口.*加好映射后一分钟内/)
  // a forward without a port asks for a 重新部署 in its row: no contradicting note
  assert.equal(subPortsRecheckNote({}, [{ port: 30001 }, { port: 0 }]), '')
  assert.equal(subPortsRecheckNote({}, [{ port: 0 }]), '')
  assert.equal(subPortsRecheckNote({}, []), '')
})

test('v0.31 额外中转: chip, hint and the 409 help', () => {
  assert.equal(viaRelaysLabel({ viaRelayName: '' }), '')
  assert.equal(viaRelaysLabel({ viaRelayName: '台湾节点', viaExtras: [] }), '经由 台湾节点')
  assert.equal(viaRelaysLabel({ viaRelayName: '台湾节点', viaExtras: [{ id: 3, name: '丽萨美国' }, { id: 4, name: '' }] }), '经由 台湾节点，另有 丽萨美国、#4')
  assert.equal(viaRelaysLabel({ viaRelayName: '', viaRelayId: 2 }), '经由 #2')
  assert.match(viaExtraHint(), /「· 经 它的名字」.*手动选.*自动选择、整台服务器仍然只用主中转/)
  assert.match(viaExtraHint(), /自动重新部署一次.*更新订阅/)
  assert.match(viaExtraHint(), /安全组.*新中转的 IP/)
  assert.match(serverErrorHelp('via_twin_in_use'), /设备、规则或规则方案使用.*对应的原节点.*再去掉这条中转/)
  assert.match(serverErrorHelp('direct_twin_in_use'), /直连节点还在被使用.*原节点/)
})

test('v0.31 额外中转: choices and PUT bodies', () => {
  const r = (id: number, name: string, roleRelay = true) => ({ id, name, roleRelay, inbounds: [] as any[] })
  const relays = [r(1, '美国动态家宽', false), r(2, '台湾节点'), r(3, '丽萨美国'), r(4, '日本')]
  relays[0]!.inbounds = [{ key: 'a' }]
  const exit = { id: 1, viaRelayId: 2, viaExtraIds: [3] }
  assert.deepEqual(extraRelayChoices(exit, relays).map(x => x.id), [4])
  assert.deepEqual(extraRelayChoices({ id: 1, viaRelayId: null, viaExtraIds: [] }, relays), [])
  assert.deepEqual(extraRelayChoices({ id: 1, viaRelayId: 2, viaExtraIds: Array.from({ length: MAX_VIA_EXTRAS }, (_, i) => 10 + i) }, relays), [])
  // the primary select: extras are listed (swap), 直接连接 is disabled while extras exist
  const opts = primaryViaOptions(exit, relays, () => '运行中')
  assert.deepEqual(opts[0], { value: 0, label: '不经过中转（直接连接）', disabled: true, title: '先去掉下面的额外中转' })
  assert.deepEqual(opts.slice(1).map(o => o.label), ['台湾节点（运行中）', '丽萨美国（额外中转，选它会和主中转互换）', '日本（运行中）'])
  assert.deepEqual(primaryViaOptions({ id: 1, viaRelayId: 2 }, relays, () => 'x')[0], { value: 0, label: '不经过中转（直接连接）' })
  // add / remove send the whole list; a lone primary never touches the extras
  assert.deepEqual(addExtraBody(exit, 4), { viaExtraIds: [3, 4] })
  assert.deepEqual(addExtraBody(exit, 3), { viaExtraIds: [3] })
  assert.deepEqual(removeExtraBody(exit, 3), { viaExtraIds: [] })
  assert.deepEqual(removeExtraBody({ id: 1 }, 3), { viaExtraIds: [] })
  assert.deepEqual(relayRouteBody(exit, 4), { viaExtraIds: [3, 4] })
  assert.deepEqual(relayRouteBody({ id: 1, viaRelayId: null }, 2), { viaRelayId: 2 })
})

test('v0.31 额外中转: who goes through a server', () => {
  const servers = [
    { id: 1, name: '美国动态家宽', viaRelayId: 2, viaExtraIds: [3] },
    { id: 5, name: '东京', viaRelayId: 3, viaExtraIds: [] },
    { id: 3, name: '丽萨美国', viaRelayId: null },
  ]
  assert.deepEqual(viaUsersOf(servers, 3), { primary: ['东京'], extra: ['美国动态家宽'] })
  assert.equal(viaUsersText(viaUsersOf(servers, 3)), '服务器「东京」经过它中转；服务器「美国动态家宽」把它当作额外中转')
  assert.equal(viaUsersText(viaUsersOf(servers, 9)), '')
})
