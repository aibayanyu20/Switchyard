import type { Node, RelayJob, RelayJobStep, SuggestItem } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  clockSkewText,
  credentialsOf,
  defaultSuggestSelection,
  mergeSuggestSelection,
  emptySshForm,
  firewallLabel,
  formatFingerprint,
  isHostOrIp,
  jobProgress,
  keptNodesNotice,
  matchRelayFilter,
  nodesViaRelay,
  privilegeLabel,
  recommendColor,
  recommendLabel,
  relayCardState,
  relayDisplayAddress,
  relayErrorHelp,
  relayGainText,
  refRelayId,
  relayRef,
  relaySelectionChanges,
  relayStatusMeta,
  securityGroupNotice,
  sshFormProblem,
  stepStatusIcon,
  suggestCellText,
  validateListenPort,
  validateServerAddress,
  validateSshHost,
  validateSshPort,
  validateSshUser,
} from '../src/utils/relay.ts'

test('relayRef / refRelayId', () => {
  assert.equal(relayRef(3), 'relay:3')
  assert.equal(refRelayId('relay:3'), 3)
  assert.equal(refRelayId('relay:12'), 12)
  assert.equal(refRelayId('relay:0'), null)
  assert.equal(refRelayId('relay:01'), null)
  assert.equal(refRelayId('node:3'), null)
  assert.equal(refRelayId('direct'), null)
  assert.equal(refRelayId(undefined), null)
})

test('relayStatusMeta', () => {
  assert.deepEqual(relayStatusMeta('new'), { label: '未部署', color: 'default' })
  assert.deepEqual(relayStatusMeta('deploying'), { label: '部署中', color: 'processing' })
  assert.deepEqual(relayStatusMeta('ready'), { label: '运行中', color: 'success' })
  assert.deepEqual(relayStatusMeta('failed'), { label: '部署失败', color: 'error' })
  assert.deepEqual(relayStatusMeta('unreachable'), { label: '连不上', color: 'warning' })
  assert.equal(relayStatusMeta('weird').color, 'default')
})

test('relayCardState', () => {
  assert.deepEqual(relayCardState({ status: 'ready', enabled: true }), { status: 'ok', pill: '运行中' })
  assert.equal(relayCardState({ status: 'unreachable', enabled: true }).status, 'warn')
  assert.equal(relayCardState({ status: 'failed', enabled: true }).status, 'bad')
  assert.equal(relayCardState({ status: 'new', enabled: true }).status, 'off')
  assert.deepEqual(relayCardState({ status: 'ready', enabled: false }), { status: 'off', pill: '已停用 · 运行中' })
})

test('stepStatusIcon', () => {
  assert.equal(stepStatusIcon('pending').icon, 'clock')
  assert.equal(stepStatusIcon('running').icon, 'loading')
  assert.equal(stepStatusIcon('done').icon, 'check')
  assert.equal(stepStatusIcon('warn').icon, 'warning')
  assert.equal(stepStatusIcon('failed').icon, 'close')
  assert.equal(stepStatusIcon('skipped').icon, 'minus')
  assert.equal(stepStatusIcon('??').icon, 'clock')
})

function step(id: string, status: RelayJobStep['status'], progress: RelayJobStep['progress'] = null): RelayJobStep {
  return { id, title: id, status, message: '', log: '', progress, startedAt: null, endedAt: null, durationMs: 0 }
}
function job(steps: RelayJobStep[], status: RelayJob['status'] = 'running'): RelayJob {
  return { id: 'j0123456789abcdef', relayId: 1, kind: 'deploy', status, current: '', code: '', error: '', hint: '', steps, startedAt: '', finishedAt: null, result: null, applyResult: null }
}

test('jobProgress', () => {
  assert.equal(jobProgress(null), 0)
  assert.equal(jobProgress(job([])), 0)
  assert.equal(jobProgress(job([step('a', 'done'), step('b', 'warn'), step('c', 'pending'), step('d', 'pending')])), 50)
  assert.equal(jobProgress(job([step('a', 'done'), step('b', 'running', { done: 50, total: 100 })])), 75)
  assert.equal(jobProgress(job([step('a', 'skipped'), step('b', 'failed')], 'failed')), 100)
  assert.equal(jobProgress(job([step('a', 'done'), step('b', 'pending')], 'succeeded')), 100)
  assert.equal(jobProgress(job([step('a', 'running', { done: 5, total: 0 })])), 0)
})

test('recommendLabel / recommendColor / suggestCellText', () => {
  assert.equal(recommendLabel('relay'), '需要中转')
  assert.equal(recommendLabel('direct'), '直连即可')
  assert.equal(recommendLabel('either'), '都能用')
  assert.equal(recommendLabel('unreachable'), '都不通')
  assert.equal(recommendColor('unreachable'), 'error')
  assert.equal(suggestCellText({ ok: true, latencyMs: 182 }), '182 ms')
  assert.equal(suggestCellText({ ok: false, latencyMs: -1 }), '不通')
})

function item(nodeId: number, recommend: SuggestItem['recommend'], currentRelayId: number | null = null) {
  return { nodeId, recommend, currentRelayId }
}

test('defaultSuggestSelection', () => {
  const items = [
    item(1, 'relay'),
    item(2, 'direct'),
    item(3, 'either', 7),
    item(4, 'direct', 7),
    item(5, 'unreachable', 7),
    item(6, 'either'),
    item(7, 'relay', 9),
  ]
  assert.deepEqual(defaultSuggestSelection(items, 7), [1, 3, 7])
})

test('mergeSuggestSelection keeps untested and unreachable members', () => {
  // current: 10 (disabled, on relay, not tested), 4 (direct), 5 (unreachable member), 3 (either member)
  const items = [item(1, 'relay'), item(3, 'either', 7), item(4, 'direct', 7), item(5, 'unreachable', 7), item(6, 'either'), item(8, 'unreachable')]
  const out = mergeSuggestSelection([10, 4, 5, 3], items)
  assert.deepEqual([...out].sort((a, b) => a - b), [1, 3, 5, 10])
})

test('relaySelectionChanges', () => {
  const nodes = [{ id: 1, relayId: null }, { id: 2, relayId: 7 }, { id: 3, relayId: 7 }, { id: 4, relayId: 9 }]
  assert.deepEqual(relaySelectionChanges(nodes, 7, [1, 2, 4]), { set: [1, 4], clear: [3] })
  assert.deepEqual(relaySelectionChanges(nodes, 7, [2, 3]), { set: [], clear: [] })
  // nodes of 我的服务器 follow their server (the API refuses them): never set or cleared here
  const gen = [...nodes, { id: 5, relayId: 7, serverId: 2 }, { id: 6, relayId: null, serverId: 2 }]
  assert.deepEqual(relaySelectionChanges(gen, 7, [2, 3, 6]), { set: [], clear: [] })
})

test('nodesViaRelay / matchRelayFilter', () => {
  const nodes = [{ id: 1, relayId: null }, { id: 2, relayId: 7 }, { id: 3, relayId: 9 }] as Pick<Node, 'id' | 'relayId'>[]
  assert.deepEqual(nodesViaRelay(nodes, 7).map(n => n.id), [2])
  assert.deepEqual(nodes.filter(n => matchRelayFilter(n, 'via')).map(n => n.id), [2, 3])
  assert.deepEqual(nodes.filter(n => matchRelayFilter(n, 'direct')).map(n => n.id), [1])
  assert.deepEqual(nodes.filter(n => matchRelayFilter(n, 9)).map(n => n.id), [3])
  assert.equal(nodes.filter(n => matchRelayFilter(n, 'all')).length, 3)
  assert.equal(nodes.filter(n => matchRelayFilter(n, undefined)).length, 3)
})

test('validateSshHost', () => {
  for (const ok of ['203.0.113.7', 'relay.example.com', 'vps1', '2001:db8::1', '::1', 'fe80::1:2.3.4.5', 'a-b.c'])
    assert.equal(validateSshHost(ok), '', ok)
  assert.equal(validateSshHost(' 1.2.3.4 '), '')
  assert.equal(validateSshHost(''), '请填写服务器地址')
  for (const bad of ['http://1.2.3.4', '1.2.3.4:22', 'root@1.2.3.4', 'a b', '1.2.3.999', 'host/path', '[::1]', '-bad.com', 'a..b', '1:2:3:4:5:6:7:8:9', `${'a'.repeat(64)}.com`])
    assert.equal(validateSshHost(bad), 'SSH 地址无效：只填 IP 或域名，不要带端口和 http://', bad)
  assert.equal(isHostOrIp('x'.repeat(254)), false)
})

test('validateServerAddress / user / ports', () => {
  assert.equal(validateServerAddress(''), '')
  assert.equal(validateServerAddress('10.0.0.1'), '')
  assert.equal(validateServerAddress('http://x'), '入口地址无效')
  assert.equal(validateSshUser('root'), '')
  assert.equal(validateSshUser('deploy_user.1'), '')
  assert.equal(validateSshUser('Root'), 'SSH 用户名无效')
  assert.equal(validateSshUser('1abc'), 'SSH 用户名无效')
  assert.equal(validateSshUser('a'.repeat(33)), 'SSH 用户名无效')
  assert.equal(validateSshPort(22), '')
  assert.equal(validateSshPort(0), 'SSH 端口无效（1-65535）')
  assert.equal(validateSshPort(70000), 'SSH 端口无效（1-65535）')
  assert.equal(validateListenPort(null), '')
  assert.equal(validateListenPort(0), '')
  assert.equal(validateListenPort(34127), '')
  assert.equal(validateListenPort(1023), '中转端口必须在 1024-65535 之间')
  assert.equal(validateListenPort(22), '中转端口必须在 1024-65535 之间')
  assert.equal(validateListenPort(65536), '中转端口必须在 1024-65535 之间')
})

test('display helpers', () => {
  assert.equal(formatFingerprint(''), '—')
  assert.equal(formatFingerprint('SHA256:abc'), 'SHA256:abc')
  assert.equal(formatFingerprint('abc'), 'SHA256:abc')
  assert.match(firewallLabel('ufw'), /自动放行/)
  assert.match(firewallLabel('iptables-drop'), /手动放行/)
  assert.equal(firewallLabel(''), '未检测到')
  assert.equal(privilegeLabel('root'), 'root')
  assert.equal(privilegeLabel('sudo-nopasswd'), 'sudo（免密码）')
  assert.equal(privilegeLabel('sudo-password'), 'sudo（需要密码）')
  assert.equal(securityGroupNotice(34127), '请在云服务商控制台的「安全组/防火墙」放行 TCP 和 UDP 端口 34127')
  assert.equal(clockSkewText(-45), '相差 45 秒')
  assert.equal(clockSkewText(1), '基本一致')
  assert.notEqual(relayErrorHelp('ssh_timeout'), '')
  assert.equal(relayErrorHelp('nope'), '')
  // through another server the help must not send the user to choose one first
  assert.match(relayErrorHelp('ssh_dns'), /拼错.*国外.*「连接方式」/)
  assert.doesNotMatch(relayErrorHelp('ssh_dns'), /IP/)
  assert.match(relayErrorHelp('ssh_dns', true), /换一台/)
  assert.match(relayErrorHelp('ssh_timeout'), /「连接方式」/)
  assert.doesNotMatch(relayErrorHelp('ssh_timeout', true), /「连接方式」/)
  // the field is hidden while there is no other server
  assert.doesNotMatch(relayErrorHelp('ssh_dns', false, false), /「连接方式」/)
  assert.match(relayErrorHelp('ssh_timeout', false, false), /先添加一台/)
  assert.match(relayErrorHelp('ssh_via'), /中间那台/)
  assert.equal(relayDisplayAddress({ host: '1.2.3.4', serverAddress: '', listenPort: 9 }), '1.2.3.4:9')
  assert.equal(relayDisplayAddress({ host: '1.2.3.4', serverAddress: '2001:db8::1', listenPort: 9 }), '[2001:db8::1]:9')
})

test('credentialsOf only sends the fields of the chosen auth type', () => {
  const f = { ...emptySshForm(), password: 'pw', privateKey: ' KEY ', passphrase: 'pp', sudoPassword: '' }
  assert.deepEqual(credentialsOf(f), { password: 'pw' })
  assert.deepEqual(credentialsOf({ ...f, authType: 'key', sudoPassword: 's' }), { privateKey: 'KEY', passphrase: 'pp', sudoPassword: 's' })
  assert.deepEqual(credentialsOf({ ...emptySshForm() }), {})
})

test('sshFormProblem', () => {
  const f = { ...emptySshForm(), host: '1.2.3.4', password: 'x' }
  assert.equal(sshFormProblem(f), '')
  assert.equal(sshFormProblem({ ...f, password: '' }), '请填写 SSH 密码')
  assert.equal(sshFormProblem({ ...f, authType: 'key' }), '请粘贴或选择私钥文件')
  assert.equal(sshFormProblem({ ...f, listenPort: 80 }), '中转端口必须在 1024-65535 之间')
  assert.match(sshFormProblem({ ...f, host: '' }), /请填写/)
})

test('relayGainText', () => {
  const ok = (ms: number) => ({ ok: true, latencyMs: ms, error: '' })
  const fail = { ok: false, latencyMs: -1, error: 'x' }
  assert.equal(relayGainText({ direct: ok(300), viaRelay: ok(120) }), '经中转更快 180 ms')
  assert.equal(relayGainText({ direct: ok(100), viaRelay: ok(120) }), '')
  assert.equal(relayGainText({ direct: fail, viaRelay: ok(90) }), '经中转更快 90 ms')
  assert.equal(relayGainText({ direct: ok(90), viaRelay: fail }), '')
})

test('v0.30: keptNodesNotice names the nodes a server rename left alone', () => {
  assert.equal(keptNodesNotice(['家宽 VLESS']), '这些节点的名字是单独改过的，没有跟着服务器改名：家宽 VLESS。要改请到「节点」页编辑它们')
  assert.match(keptNodesNotice(['a', 'b', 'c'], 2), /：a、b 等 3 个。/)
})
