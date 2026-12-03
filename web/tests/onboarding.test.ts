import type { Node, Rule, ServerAddress } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  addressChoices,
  autoHost,
  buildRoute,
  checkErrorSuggestions,
  checklistSteps,
  checkSuggestions,
  countryName,
  currentStep,
  defaultNode,
  defaultRouteChoice,
  detectMode,
  deviceWorking,
  emptyBasics,
  guessOs,
  checkRows,
  privateIpv4,
  proxyPackKeys,
  publicHostProblem,
  routeChoiceProblem,
  routeExit,
  routeSentence,
  rulePreview,
  setRouteExit,
  sortNodesForPick,
  switchMode,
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
  // no host step unless asked for (single private IP is saved silently)
  assert.deepEqual(s.map(x => x.key), ['node', 'device', 'check'])
  assert.deepEqual(s.map(x => x.done), [false, false, false])
  assert.equal(currentStep(s), 0)

  s = checklistSteps({ ...base, needsHost: true })
  assert.deepEqual(s.map(x => x.key), ['host', 'node', 'device', 'check'])
  assert.equal(currentStep(s), 0)

  s = checklistSteps({ ...base, needsHost: true, publicHost: '10.0.0.2', skipNodes: true })
  assert.deepEqual(s.map(x => x.done), [true, true, false, false])
  assert.equal(s[1].skipped, true)
  assert.equal(currentStep(s), 2)

  s = checklistSteps({ ...base, needsHost: true, publicHost: ' ', nodes: 3, devices: 1, checked: true })
  assert.deepEqual(s.map(x => x.done), [false, true, true, true])
  assert.equal(s[1].skipped, false)

  // check only counts while a device exists, and never while health is bad
  s = checklistSteps({ publicHost: 'h', nodes: 1, devices: 0, checked: true, skipNodes: false })
  assert.equal(s.at(-1)!.done, false)
  s = checklistSteps({ publicHost: 'h', nodes: 1, devices: 2, checked: true, skipNodes: false })
  assert.equal(currentStep(s), -1)
  s = checklistSteps({ publicHost: 'h', nodes: 1, devices: 2, checked: true, skipNodes: false, blocked: true })
  assert.equal(currentStep(s), 2)
})

test('autoHost: only a single private IPv4 is saved silently', () => {
  const a = (ip: string, priv: boolean, family: 'ipv4' | 'ipv6' = 'ipv4'): ServerAddress => ({ ip, interface: 'eth0', family, private: priv })
  assert.equal(autoHost([a('192.168.1.10', true), a('203.0.113.1', false), a('fd00::1', true, 'ipv6')]), '192.168.1.10')
  assert.equal(autoHost([a('192.168.1.10', true), a('10.0.0.2', true)]), null)
  assert.equal(autoHost([a('203.0.113.1', false)]), null)
  assert.equal(autoHost([]), null)
  assert.deepEqual(privateIpv4([a('10.0.0.2', true), a('10.0.0.2', true)]), ['10.0.0.2'])
})

test('deviceWorking: check ok, or 旁路由 traffic seen; disabled never', () => {
  const d = { enabled: true, access: 'socks5' as const, lastCheck: null }
  assert.equal(deviceWorking(d), false)
  assert.equal(deviceWorking({ ...d, lastCheck: { ok: true } }), true)
  assert.equal(deviceWorking({ ...d, enabled: false, lastCheck: { ok: true } }), false)
  const gw = { enabled: true, access: 'gateway' as const, lastCheck: null }
  assert.equal(deviceWorking(gw, { online: false, connections: 0, gatewayConnections: 2 }), true)
  assert.equal(deviceWorking(gw, { online: false, connections: 0, gatewayLastSeen: '2026-01-01T00:00:00Z' }), true)
  assert.equal(deviceWorking(gw, { online: false, connections: 0, gatewayLastSeen: null }), false)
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
  // never a timed-out node while a healthy one exists
  assert.equal(defaultNode([node(1, -1), node(2, 900)])?.id, 2)
})

test('rulePreview reads like plain language', () => {
  const label = (r: string) => (r === 'direct' ? '直连' : r === 'block' ? '拦截' : '美国-01')
  const smart = buildMode('smart', { node: 'node:7', blockAds: true })
  assert.deepEqual(
    rulePreview(smart.rules, smart.defaultOutbound, label).map(l => `${l.subject} → ${l.label}`),
    ['内网 → 直连', '广告 → 拦截', '国内网站 → 直连', '更多国内网站 → 直连', '国内 IP → 直连', '其他 → 美国-01'],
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
  assert.deepEqual(built.rules.map(r => r.note), ['局域网直连', '国内直连', '更多国内网站', '国内 IP'])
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

test('detectMode recognises the presets', () => {
  const smart = buildMode('smart', { node: 'node:7', blockAds: true })
  assert.equal(detectMode(smart.rules, smart.defaultOutbound), 'smart')
  const all = buildMode('proxy-all', { node: 'node:7' })
  assert.equal(detectMode(all.rules, all.defaultOutbound), 'proxy-all')
  const only = buildMode('only-sites', { node: 'node:7', packs: ['ai', 'streaming'] })
  assert.equal(detectMode(only.rules, only.defaultOutbound), 'only-sites')
  assert.deepEqual(proxyPackKeys(only.rules), ['ai', 'streaming'])
  assert.equal(detectMode([], 'direct'), 'direct-all')
  assert.equal(detectMode(null, 'block'), 'custom')
  const custom: Rule[] = [{ id: 1, enabled: true, match: { domain: ['x.com'] }, outbound: 'block', note: '' }]
  assert.equal(detectMode(custom, 'direct'), 'custom')
  assert.equal(routeExit(only.rules, only.defaultOutbound), 'node:7')
  assert.equal(routeExit(smart.rules, smart.defaultOutbound), 'node:7')
  assert.equal(routeExit([], 'direct'), null)
})

test('switchMode keeps the user rules and 去广告', () => {
  const mine: Rule = { id: 9, enabled: true, match: { domainSuffix: ['corp.example'] }, outbound: 'direct', note: '公司内网' }
  const smart = buildMode('smart', { node: 'node:7', blockAds: true })
  const start = [mine, ...smart.rules]

  const all = switchMode(start, smart.defaultOutbound, 'proxy-all', null)
  assert.equal(all.defaultOutbound, 'node:7')
  assert.equal(detectMode(all.rules, all.defaultOutbound), 'proxy-all')
  assert.ok(all.rules.some(r => r.note === '公司内网'))
  assert.ok(all.rules.some(r => r.note === '去广告'))
  assert.ok(!all.rules.some(r => r.note === '国内直连'))

  const only = switchMode(all.rules, all.defaultOutbound, 'only-sites', null)
  assert.equal(only.defaultOutbound, 'direct')
  assert.deepEqual(proxyPackKeys(only.rules), ['ai', 'dev'])
  assert.equal(routeExit(only.rules, only.defaultOutbound), 'node:7')
  assert.ok(only.rules.some(r => r.note === '公司内网'))

  const back = switchMode(only.rules, only.defaultOutbound, 'smart', null)
  assert.equal(detectMode(back.rules, back.defaultOutbound), 'smart')
  assert.deepEqual(proxyPackKeys(back.rules), [])
  assert.equal(back.rules.filter(r => r.note === '局域网直连').length, 1)

  const direct = switchMode(back.rules, back.defaultOutbound, 'direct-all', null)
  assert.equal(direct.defaultOutbound, 'direct')
  assert.deepEqual(direct.rules.map(r => r.note), ['公司内网'])
})

test('setRouteExit changes the right outbound', () => {
  const smart = buildMode('smart', { node: 'node:7' })
  assert.equal(setRouteExit(smart.rules, smart.defaultOutbound, 'node:8').defaultOutbound, 'node:8')
  const only = buildMode('only-sites', { node: 'node:7', packs: ['ai'] })
  const moved = setRouteExit(only.rules, only.defaultOutbound, 'node:8')
  assert.equal(moved.defaultOutbound, 'direct')
  assert.equal(routeExit(moved.rules, moved.defaultOutbound), 'node:8')
  assert.equal(moved.rules.find(r => r.note === '局域网直连')?.outbound, 'direct')
})

test('routeSentence', () => {
  assert.equal(routeSentence('smart', '美国-01'), '国内直连 · 其他走 美国-01')
  assert.equal(routeSentence('smart', '美国-01', [], 'long'), '国内网站直连，其他走 美国-01')
  assert.equal(routeSentence('proxy-all', 'HK'), '全部走 HK')
  assert.equal(routeSentence('only-sites', 'HK', ['ai', 'dev']), 'AI 服务、开发工具 走 HK，其他直连')
  assert.equal(routeSentence('direct-all', ''), '全部直连')
})

test('guessOs picks the tab for the current browser', () => {
  assert.equal(guessOs('Mozilla/5.0 (Windows NT 10.0; Win64; x64)'), 'windows')
  assert.equal(guessOs('Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)'), 'macos')
  assert.equal(guessOs('Mozilla/5.0 (X11; Linux x86_64)'), 'linux')
  assert.equal(guessOs('Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) Mobile'), 'mobile')
  assert.equal(guessOs('Mozilla/5.0 (Linux; Android 14) Mobile'), 'mobile')
  assert.equal(guessOs('curl/8'), 'browser')
})

test('checkRows: the first failing row explains itself', () => {
  const idle = checkRows({})
  assert.deepEqual(idle.map(r => r.state), ['idle', 'idle', 'idle'])

  const ok = checkRows({ result: { ok: true, error: '', exitIp: '1.2.3.4', location: 'US' }, exitText: '出口 1.2.3.4 · 美国' })
  assert.deepEqual(ok.map(r => r.state), ['ok', 'ok', 'ok'])
  assert.equal(ok[2].label, '能访问外网（出口 1.2.3.4 · 美国）')

  const down = checkRows({ result: { ok: false, error: '代理端口没有监听，sing-box 可能未运行', exitIp: '', location: '' }, suggestions: checkSuggestions({ error: '代理端口没有监听', outbound: 'direct' }) })
  assert.deepEqual(down.map(r => r.state), ['bad', 'idle', 'idle'])
  assert.equal(down[0].action, 'overview')

  const auth = checkRows({ result: { ok: false, error: '代理认证失败', exitIp: '', location: '' } })
  assert.deepEqual(auth.map(r => r.state), ['ok', 'bad', 'idle'])

  const net = checkRows({ result: { ok: false, error: '节点连接失败：EOF', exitIp: '', location: '' }, suggestions: checkSuggestions({ error: '节点连接失败：EOF', outbound: 'node:3' }) })
  assert.deepEqual(net.map(r => r.state), ['ok', 'ok', 'bad'])
  assert.match(net[2].detail ?? '', /换一个节点/)
  assert.equal(net[2].action, 'latency')

  const off = checkRows({ failure: { status: 409, message: '设备已停用' } })
  assert.deepEqual(off.map(r => r.state), ['ok', 'bad', 'idle'])
  const unavailable = checkRows({ failure: { status: 503, message: 'x' } })
  assert.equal(unavailable[0].state, 'bad')

  const gw = checkRows({ gateway: true, result: { ok: false, error: '最近 5 分钟没有收到流量', exitIp: '', location: '', mode: 'gateway' } })
  assert.deepEqual(gw.map(r => r.state), ['ok', 'bad', 'idle'])
  const gwOff = checkRows({ gateway: true, result: { ok: false, error: '旁路由未开启', exitIp: '', location: '', mode: 'gateway' } })
  assert.equal(gwOff[0].state, 'bad')
})
