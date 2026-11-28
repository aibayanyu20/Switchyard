import type { Node, Rule, ServerAddress } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  addressChoices,
  buildRoute,
  checkErrorSuggestions,
  checklistSteps,
  checkSuggestions,
  countryName,
  currentStep,
  defaultNode,
  defaultRouteChoice,
  emptyBasics,
  publicHostProblem,
  routeChoiceProblem,
  rulePreview,
  sortNodesForPick,
  wizardDeviceInput,
} from '../src/components/onboarding/onboarding.ts'
import { buildMode } from '../src/utils/presets.ts'

test('addressChoices: private first, IPv4 before IPv6, page host appended once', () => {
  const addrs: ServerAddress[] = [
    { ip: '203.0.113.7', interface: 'eth0', family: 'ipv4', private: false },
    { ip: 'fd00::2', interface: 'eth1', family: 'ipv6', private: true },
    { ip: '192.168.10.2', interface: 'eth1', family: 'ipv4', private: true },
  ]
  const got = addressChoices(addrs, 'nas.lan')
  assert.deepEqual(got.map(c => c.value), ['192.168.10.2', 'fd00::2', '203.0.113.7', 'nas.lan'])
  assert.equal(got[0].hint, 'eth1 · 内网')
  assert.equal(got[1].hint, 'eth1 · 内网 · IPv6')
  assert.equal(got[3].hint, '当前浏览器访问的地址')
  // page host already listed / loopback → not duplicated
  assert.equal(addressChoices(addrs, '192.168.10.2').length, 3)
  assert.equal(addressChoices(addrs, 'localhost').length, 3)
  assert.equal(addressChoices(addrs, '127.0.0.1').length, 3)
  assert.equal(addressChoices([], '[fd00::9]')[0].value, 'fd00::9')
})

test('checklist steps and current step', () => {
  const base = { publicHost: '', nodes: 0, devices: 0, checked: false, skipNodes: false }
  let s = checklistSteps(base)
  assert.deepEqual(s.map(x => x.done), [false, false, false, false])
  assert.equal(currentStep(s), 0)

  s = checklistSteps({ ...base, publicHost: '10.0.0.2', skipNodes: true })
  assert.deepEqual(s.map(x => x.done), [true, true, false, false])
  assert.equal(s[1].skipped, true)
  assert.equal(currentStep(s), 2)

  s = checklistSteps({ ...base, publicHost: ' ', nodes: 3, devices: 1, checked: true })
  assert.deepEqual(s.map(x => x.done), [false, true, true, true])
  assert.equal(s[1].skipped, false)

  // check only counts while a device exists
  s = checklistSteps({ publicHost: 'h', nodes: 1, devices: 0, checked: true, skipNodes: false })
  assert.equal(s[3].done, false)
  s = checklistSteps({ publicHost: 'h', nodes: 1, devices: 2, checked: true, skipNodes: false })
  assert.equal(currentStep(s), -1)
})

function node(id: number, latencyMs: number | null, enabled = true): Node {
  return {
    id,
    name: `n${id}`,
    source: '',
    protocol: 'vless',
    server: 's',
    port: 443,
    transport: '',
    security: '',
    outbound: {},
    shareLink: '',
    enabled,
    latencyMs,
    latencyAt: null,
    createdAt: '',
    updatedAt: '',
  }
}

test('sortNodesForPick: fastest first, untested next, timeouts last, disabled dropped', () => {
  const ns = [node(1, null), node(2, 300), node(3, -1), node(4, 80), node(5, 10, false), node(6, null)]
  assert.deepEqual(sortNodesForPick(ns).map(n => n.id), [4, 2, 1, 6, 3])
  assert.equal(defaultNode(ns)?.id, 4)
  assert.equal(defaultNode([node(1, -1), node(2, null)])?.id, 2)
  assert.equal(defaultNode([node(1, 5, false)]), undefined)
})

test('rulePreview reads like plain language', () => {
  const label = (r: string) => (r === 'direct' ? '直连' : r === 'block' ? '拦截' : '美国-01')
  const smart = buildMode('smart', { node: 'node:7', blockAds: true })
  assert.deepEqual(
    rulePreview(smart.rules, smart.defaultOutbound, label).map(l => `${l.subject} → ${l.label}`),
    ['内网 → 直连', '广告 → 拦截', '国内网站 → 直连', '其他 → 美国-01'],
  )
  const only = buildMode('only-sites', { node: 'node:7', packs: ['ai', 'dev'] })
  assert.deepEqual(
    rulePreview(only.rules, only.defaultOutbound, label).map(l => `${l.subject} → ${l.label}`),
    ['内网 → 直连', 'AI 服务 → 美国-01', '开发工具 → 美国-01', '其他 → 直连'],
  )
  const direct = buildMode('direct-all', { node: 'direct' })
  assert.deepEqual(rulePreview(direct.rules, direct.defaultOutbound, label).map(l => `${l.subject} → ${l.label}`), ['全部 → 直连'])

  const custom: Rule[] = [
    { id: 1, enabled: true, match: { domainSuffix: ['a.com', 'b.com', 'c.com'] }, outbound: 'block', note: '' },
    { id: 2, enabled: false, match: { domain: ['x.com'] }, outbound: 'block', note: '' },
  ]
  assert.deepEqual(rulePreview(custom, 'direct', label).map(l => l.subject), ['a.com、b.com 等', '其他'])
})

test('countryName', () => {
  assert.equal(countryName('US'), '美国')
  assert.equal(countryName('hk'), '中国香港')
  assert.equal(countryName('JP'), '日本')
  assert.equal(countryName('XK'), 'XK')
  assert.equal(countryName(''), '未知')
})

test('checkSuggestions point at a concrete fix', () => {
  const block = checkSuggestions({ outbound: 'block', error: '出口为"拦截"' })
  assert.equal(block.length, 1)
  assert.equal(block[0].action, 'rules')

  const nodeFail = checkSuggestions({ outbound: 'node:3', error: '节点连接失败: i/o timeout' })
  const actions = nodeFail.map(s => s.action)
  assert.ok(actions.includes('latency'))
  assert.equal(actions.at(-1), 'overview')

  const direct = checkSuggestions({ outbound: 'direct', error: 'dial tcp: connection refused' })
  assert.ok(direct.some(s => s.action === 'settings'))

  assert.equal(checkErrorSuggestions({ status: 409, message: '设备已停用' }).suggestions[0].action, 'enable')
  assert.equal(checkErrorSuggestions({ status: 503, message: 'x' }).suggestions[0].action, 'overview')
  assert.equal(checkErrorSuggestions({ status: 500, message: '' }).message, '检测请求失败')
})

test('checkSuggestions: each server message maps to its real cause', () => {
  const acts = (error: string, outbound: string) => checkSuggestions({ error, outbound: outbound as 'direct' }).map(s => s.action)
  const texts = (error: string, outbound: string) => checkSuggestions({ error, outbound: outbound as 'direct' }).map(s => s.text).join('|')

  // sing-box down: only the overview hint, even via a node
  assert.deepEqual(acts('代理端口没有监听，sing-box 可能未运行', 'node:3'), ['overview'])
  // auth: one hint, no node swapping
  const auth = checkSuggestions({ error: '代理认证失败（用户名或密码不对）', outbound: 'node:3' })
  assert.equal(auth.length, 1)
  assert.match(auth[0].text, /认证/)
  // check URL problems → settings only
  assert.deepEqual(acts('检测地址返回的内容里没有找到 IP', 'node:3'), ['settings'])
  assert.deepEqual(acts('检测地址一直在跳转（HTTP 301），代理本身是通的；请在设置里把检测地址改成最终地址', 'node:3'), ['settings'])
  // blocked
  assert.deepEqual(acts('出口为『拦截』，该地址被规则拦截', 'block'), ['rules'])
  // node timeout: swap + latency once each
  const nodeTimeout = acts('超时（10 秒）：节点可能不可用', 'node:3')
  assert.deepEqual(nodeTimeout, ['none', 'latency', 'overview'])
  assert.match(texts('超时（10 秒）：节点可能不可用', 'node:3'), /换一个节点/)
  // direct timeout: no node advice, check the server's own internet
  const directTimeout = texts('超时（10 秒）：节点可能不可用', 'direct')
  assert.doesNotMatch(directTimeout, /换一个节点|测速/)
  assert.match(directTimeout, /服务器本身能访问外网/)
  assert.ok(!acts('超时（10 秒）：节点可能不可用', 'direct').includes('latency'))
  // upstream failures
  assert.deepEqual(acts('节点连接失败：EOF', 'node:3'), ['none', 'latency', 'overview'])
  assert.deepEqual(acts('节点连接失败：检测地址返回 HTTP 502', 'node:3'), ['none', 'latency', 'settings', 'overview'])
  assert.deepEqual(acts('直连失败：检测地址返回 HTTP 502', 'direct'), ['none', 'settings', 'overview'])
  // never duplicate a link
  for (const [e, o] of [['直连失败：检测地址返回 HTTP 500', 'direct'], ['超时（10 秒）：节点可能不可用', 'node:1']]) {
    const a = acts(e, o).filter(x => x !== 'none')
    assert.equal(new Set(a).size, a.length)
  }
})

test('publicHostProblem rejects ports and schemes, allows IPs, names and IPv6', () => {
  for (const ok of ['', '192.168.1.10', 'proxy.example.com', 'my-host', '::1', 'fe80::1%eth0', '2001:db8::1', '[2001:db8::1]', '  10.0.0.2  '])
    assert.equal(publicHostProblem(ok), '', ok)
  for (const bad of ['192.168.1.10:7890', 'proxy.example.com:1080', 'http://192.168.1.10', 'https://a.com', 'a.com/x', 'user@a.com', '1.2.3.4 5', '[2001:db8::1]:1080', 'a_b$c'])
    assert.notEqual(publicHostProblem(bad), '', bad)
  assert.match(publicHostProblem('1.2.3.4:1080'), /不要带端口/)
  assert.match(publicHostProblem('http://1.2.3.4'), /http/)
})

test('route choice validation and build', () => {
  const c = defaultRouteChoice()
  assert.equal(c.mode, 'smart')
  assert.match(routeChoiceProblem(c), /节点/)
  assert.equal(routeChoiceProblem({ ...c, mode: 'direct-all' }), '')
  assert.equal(routeChoiceProblem({ ...c, node: 'node:2' }), '')
  assert.match(routeChoiceProblem({ ...c, mode: 'only-sites', node: 'node:2', packs: [] }), /勾选/)
  const built = buildRoute({ ...c, node: 'node:2' })
  assert.equal(built.defaultOutbound, 'node:2')
  assert.deepEqual(built.rules.map(r => r.note), ['局域网直连', '国内直连'])
  assert.equal(buildRoute({ ...c, mode: 'direct-all' }).defaultOutbound, 'direct')
})

test('wizardDeviceInput trims and carries the built rules', () => {
  const input = wizardDeviceInput(
    { ...emptyBasics(), name: '  爬虫 VM ', note: ' x ' },
    { mode: 'proxy-all', node: 'node:9', packs: [], blockAds: true },
  )
  assert.equal(input.name, '爬虫 VM')
  assert.equal(input.note, 'x')
  assert.equal(input.username, '')
  assert.equal(input.password, '')
  assert.equal(input.enabled, true)
  assert.equal(input.defaultOutbound, 'node:9')
  assert.deepEqual(input.rules?.map(r => [r.note, r.outbound]), [['局域网直连', 'direct'], ['去广告', 'block']])
})
