import type { InboundInput } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import {
  addedPortText,
  addProtocolProblems,
  addProtocolSpecs,
  deployStartNote,
  missingProtocols,
  protocolServerOptions,
  relayRouteChoices,
  routeDoneLines,
  routeNodes,
} from '../src/utils/addNode.ts'

const ib = (key: string, protocol: string, port: number, extra = {}) => ({ key, protocol, port, label: protocol, ...extra }) as any
const spec = (protocol: string, port = 0, extra = {}): InboundInput => ({ protocol, port, portAuto: !port, ...extra }) as InboundInput
const server = (extra = {}) => ({ id: 1, sshPort: 22, roleRelay: false, listenPort: 0, inbounds: [ib('a', 'vless', 443, { security: 'reality', transport: 'tcp', flow: 'xtls-rprx-vision' })], ...extra }) as any

test('添加节点 › 协议: only protocols the server does not have, recommended first', () => {
  const entries = [
    { id: 'trojan', recommended: false },
    { id: 'vless-reality', recommended: true },
    { id: 'hysteria2', recommended: true },
  ]
  assert.deepEqual(missingProtocols(server(), entries).map(e => e.id), ['hysteria2', 'trojan'])
  assert.deepEqual(missingProtocols({ inbounds: [] }, entries).map(e => e.id), ['vless-reality', 'hysteria2', 'trojan'])
})

test('添加节点 › 协议: the port is picked like 修改协议', () => {
  // a free preset port stays; existing protocols are sent as they are (with their key)
  const out = addProtocolSpecs(server(), spec('hysteria2', 8443))
  assert.deepEqual(out.map(s => [s.key, s.protocol, s.port]), [['a', 'vless', 443], [undefined, 'hysteria2', 8443]])
  // the preset port is taken (TCP 443) → 自动
  const taken = addProtocolSpecs(server(), spec('trojan', 443))
  assert.deepEqual([taken[1]!.port, taken[1]!.portAuto], [0, true])
  // the SSH port is never used
  assert.equal(addProtocolSpecs(server({ sshPort: 8443 }), spec('trojan', 8443))[1]!.port, 0)
  // 放行的端口区间: the server picks inside the range
  assert.equal(addProtocolSpecs(server({ portRange: '30000-30100' }), spec('hysteria2', 8443))[1]!.port, 0)
  // a certificate protocol keeps 443 (the conflict is reported instead)
  const acme = addProtocolSpecs(server(), spec('trojan', 443, { security: 'tls', tlsMode: 'acme', domain: 'home.example.com', acmeEmail: 'me@example.com' }))
  assert.equal(acme[1]!.port, 443)
  assert.match(addProtocolProblems(server(), acme)[0]!, /冲突/)
  // NAT machine: a forwarded port
  const nat = server({ natPorts: [{ public: 30001, local: 443 }, { public: 30002, local: 30002 }], inbounds: [ib('a', 'vless', 443)] })
  const n = addProtocolSpecs(nat, spec('hysteria2', 8443))
  assert.deepEqual(n.map(s => s.port), [443, 30002])
  assert.deepEqual(addProtocolProblems(nat, n), [])
  // the input is not changed
  const added = spec('trojan', 443)
  addProtocolSpecs(server(), added)
  assert.equal(added.port, 443)
})

test('添加节点 › 协议: problems and texts', () => {
  assert.deepEqual(addProtocolProblems(server(), []), ['请选择一个协议'])
  assert.deepEqual(addProtocolProblems(server(), addProtocolSpecs(server(), spec('hysteria2', 8443))), [])
  assert.match(addProtocolProblems(server(), addProtocolSpecs(server(), spec('vless', 0, { security: 'reality', realityTarget: '1.2.3.4' })))[0]!, /伪装网站/)
  assert.equal(addedPortText({}, { port: 8443 }), '端口 8443')
  assert.equal(addedPortText({ natPorts: [{ public: 30001, local: 443 }] }, { port: 443 }), '端口 443（外网 30001）')
  assert.equal(addedPortText({ portRange: '30000-30100' }, { port: 0 }), '端口自动选（放行的端口区间里）')
  assert.equal(addedPortText({}, undefined), '端口自动选')
  assert.deepEqual(protocolServerOptions([
    { id: 3, name: '中转', inbounds: [], activeJobId: null },
    { id: 1, name: '美国动态家宽', inbounds: [ib('a', 'trojan', 443)], activeJobId: 'j' },
  ]), [
    { value: 1, label: '美国动态家宽（已有 1 个协议，正在部署）' },
    { value: 3, label: '中转（现在只做中转）' },
  ])
  assert.equal(deployStartNote('', ''), '')
  assert.match(deployStartNote('credentials_required', 'x'), /没有保存 SSH 登录信息.*立即部署/)
  assert.match(deployStartNote('relay_busy', 'x'), /正在执行别的任务/)
  assert.match(deployStartNote('failed', '超时'), /没能开始部署（超时）/)
})

const relay = (id: number, name: string, extra = {}) => ({ id, name, roleRelay: true, inbounds: [], ...extra }) as any

test('添加节点 › 中转线路: primary first, then the extras that are left', () => {
  const relays = [relay(1, '美国动态家宽', { roleRelay: false, inbounds: [ib('a', 'trojan', 443)] }), relay(2, '台湾节点'), relay(3, '丽萨美国'), relay(4, '日本')]
  // no primary yet: the pick becomes 「经过哪台中转」
  const direct = relayRouteChoices({ id: 1, viaRelayId: null, viaExtraIds: [] }, relays)
  assert.equal(direct.mode, 'primary')
  assert.deepEqual(direct.choices.map(r => r.id), [2, 3, 4])
  // primary 台湾节点 + extra 丽萨美国: only 日本 is left (never itself, never a server without the relay role)
  const via = relayRouteChoices({ id: 1, viaRelayId: 2, viaExtraIds: [3] }, relays)
  assert.equal(via.mode, 'extra')
  assert.deepEqual(via.choices.map(r => r.id), [4])
  // at 8 extras nothing is offered
  assert.deepEqual(relayRouteChoices({ id: 1, viaRelayId: 2, viaExtraIds: [10, 11, 12, 13, 14, 15, 16, 17] }, relays).choices, [])
})

test('添加节点 › 中转线路: the nodes that appeared and what to tell', () => {
  const nodes = [
    { id: 5, name: '美国动态家宽 · Trojan', serverId: 1, relayId: 2, directTwin: false },
    { id: 9, name: '美国动态家宽 · Trojan · 经 丽萨美国', serverId: 1, relayId: 3, directTwin: false, viaTwin: true },
    { id: 7, name: '美国动态家宽 · Trojan · 直连', serverId: 1, relayId: null, directTwin: true },
    { id: 8, name: '别的 · 经 丽萨美国', serverId: 6, relayId: 3, directTwin: false, viaTwin: true },
  ]
  assert.deepEqual(routeNodes(nodes, 1, 3, 'extra').map(n => n.id), [9])
  assert.deepEqual(routeNodes(nodes, 1, 2, 'primary').map(n => n.id), [5])
  const lines = routeDoneLines('extra', { name: '美国动态家宽', deployedAt: 'x' }, { name: '丽萨美国', hasCredentials: true }, ['美国动态家宽 · Trojan · 经 丽萨美国'])
  assert.match(lines[0]!, /多了 1 个节点.*手动选.*原来的节点不变/)
  assert.match(lines[1]!, /「丽萨美国」会自动重新部署一次.*更新订阅/)
  assert.match(lines[2]!, /安全组.*「丽萨美国」的 IP/)
  assert.match(routeDoneLines('extra', { name: 'E', deployedAt: null }, { name: 'R', hasCredentials: false }, [])[0]!, /还没有部署.*「· 经 R」/)
  assert.match(routeDoneLines('extra', { name: 'E', deployedAt: null }, { name: 'R', hasCredentials: false }, [])[1]!, /没有保存 SSH 登录信息.*立即部署/)
  assert.match(routeDoneLines('primary', { name: 'E', deployedAt: 'x' }, { name: 'R', hasCredentials: true }, ['a', 'b'])[0]!, /2 个节点现在先经过「R」/)
})

test('wiring: 添加节点 offers the server ways first', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  const dialog = src('components/nodes/AddNodeDialog.vue')
  assert.match(dialog, /title="在我的服务器上加一个协议"/)
  assert.match(dialog, /title="给服务器多加一条中转线路"/)
  assert.match(dialog, /title="导入别人的节点"/)
  // without servers 'choose' is 粘贴导入
  assert.match(dialog, /active\.value === 'choose' && relaysStore\.loaded && !hasServers\.value \? 'paste'/)
  assert.match(src('views/NodesView.vue'), /ui\.openAddNode\('choose'\)/)
  // the steps use the existing endpoints only
  assert.match(src('components/nodes/AddServerProtocol.vue'), /serversApi\.update\(s\.id, \{ inbounds:[\s\S]*serversApi\.deploy\(s\.id/)
  assert.match(src('components/nodes/AddRelayRoute.vue'), /serversApi\.update\(e\.id, relayRouteBody\(e, r\.id\)\)/)
})

test('wiring: a first relay (every node changes route) needs its own tick', () => {
  const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
  const route = src('components/nodes/AddRelayRoute.vue')
  assert.match(route, /canSubmit = computed\(\(\) => [^\n]*\(route\.value\.mode === 'extra' \|\| rerouteOk\.value\)\)/)
  assert.match(route, /<a-checkbox v-model:checked="rerouteOk">\s*我知道：「\{\{ exit\.name \}\}」现有的节点都会改为先经过/)
  assert.match(route, /改为经过「\$\{relay\.value\.name\}」/)
  // the choice card does not promise new nodes for a server without a relay
  assert.match(src('components/nodes/AddNodeDialog.vue'), /还没有中转的，选的那台会成为它的中转（现有节点改道）/)
  assert.match(src('components/nodes/AddNodeDialog.vue'), /route\?\.submitLabel/)
})
