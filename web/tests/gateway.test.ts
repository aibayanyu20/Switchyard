import type { DeviceActivity, DiscoveredClient } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { checklistSteps, currentStep, emptyBasics, wizardDeviceInput } from '../src/components/onboarding/onboarding.ts'
import {
  accessLabel,
  deviceSubtitle,
  discoveredDeviceInput,
  discoveredName,
  formatBytes,
  gatewayApplyWarning,
  gatewayCheckSuggestions,
  gatewayGuideSteps,
  gatewayServerIp,
  gatewayStatusText,
  gatewayTraffic,
  GUIDE_OS,
  guessRouterIp,
  identifierProblem,
  identifiersText,
  lanSubnetFor,
  linuxGatewayCommands,
  macosGatewayCommands,
  parseIdentifiers,
  parseLanCidrs,
  parseMac,
  parseSourceIp,
  ROUTER_BRANDS,
  routerGuideSteps,
  sortPreflight,
  splitFix,
  unclaimedClients,
  windowsGatewayCommands,
} from '../src/utils/gateway.ts'

function ok(raw: string) {
  const r = parseSourceIp(raw)
  assert.ok(!('error' in r), `${raw}: ${'error' in r ? r.error : ''}`)
  return r
}
function bad(raw: string): string {
  const r = parseSourceIp(raw)
  assert.ok('error' in r, `${raw} should be rejected`)
  return r.error
}

test('parseSourceIp canonicalises addresses and prefixes', () => {
  assert.deepEqual(ok('192.168.1.23'), { value: '192.168.1.23', family: 'ipv4', prefix: false })
  assert.deepEqual(ok(' 192.168.1.23/32 '), { value: '192.168.1.23', family: 'ipv4', prefix: false })
  assert.deepEqual(ok('192.168.1.77/24'), { value: '192.168.1.0/24', family: 'ipv4', prefix: true })
  assert.deepEqual(ok('10.1.2.3/8'), { value: '10.0.0.0/8', family: 'ipv4', prefix: true })
  assert.deepEqual(ok('FD00:0:0::23'), { value: 'fd00::23', family: 'ipv6', prefix: false })
  assert.deepEqual(ok('fd00:1:2:3::5/64'), { value: 'fd00:1:2:3::/64', family: 'ipv6', prefix: true })
  assert.deepEqual(ok('2001:db8::1/128'), { value: '2001:db8::1', family: 'ipv6', prefix: false })
  // IPv4-mapped is unmapped
  assert.deepEqual(ok('::ffff:192.168.1.5'), { value: '192.168.1.5', family: 'ipv4', prefix: false })
})

test('parseSourceIp rejects junk, special and too-wide entries with Chinese errors', () => {
  for (const s of ['', 'abc', '192.168.1', '192.168.1.256', '01.2.3.4', '1.2.3.4/33', '1.2.3.4/x', '1.2.3.4/8/2', 'fe80::1%eth0', 'fd00::/129'])
    bad(s)
  assert.match(bad('127.0.0.1'), /回环/)
  assert.match(bad('0.0.0.0'), /不是有效/)
  assert.match(bad('224.0.0.1'), /组播/)
  assert.match(bad('10.0.0.0/7'), /至少 \/8/)
  assert.match(bad('2001::/16'), /至少 \/32/)
  assert.match(bad('::1'), /不是有效/)
  assert.match(bad('ff02::1'), /组播/)
  assert.match(bad('aa-bb'), /MAC/)
})

test('parseMac accepts the usual spellings and rejects special addresses', () => {
  for (const s of ['3C:22:FB:12:34:56', '3c-22-fb-12-34-56', '3c22.fb12.3456', '3c22fb123456', ' 3c:22:fb:12:34:56 '])
    assert.deepEqual(parseMac(s), { value: '3c:22:fb:12:34:56' })
  for (const s of ['', '3c:22:fb:12:34', '3c:22-fb:12:34:56', 'zz:22:fb:12:34:56', '00:00:00:00:00:00', 'ff:ff:ff:ff:ff:ff', '01:00:5e:00:00:01'])
    assert.ok('error' in parseMac(s), s)
  // locally administered unicast is fine (iOS private Wi-Fi addresses)
  assert.deepEqual(parseMac('02:42:ac:1f:32:0b'), { value: '02:42:ac:1f:32:0b' })
})

test('parseIdentifiers splits mixed text, dedupes and collects errors', () => {
  const r = parseIdentifiers('192.168.1.23, 3C-22-FB-12-34-56\n192.168.1.23/32；fd00::1 、 oops  3c:22:fb:12:34:56')
  assert.deepEqual(r.ips, ['192.168.1.23', 'fd00::1'])
  assert.deepEqual(r.macs, ['3c:22:fb:12:34:56'])
  assert.equal(r.errors.length, 1)
  assert.match(r.errors[0], /oops/)
  assert.deepEqual(parseIdentifiers(['10.0.0.5', '']), { ips: ['10.0.0.5'], macs: [], errors: [] })
})

test('identifierProblem requires one identifier only for gateway devices', () => {
  assert.match(identifierProblem('gateway', [], []), /至少需要/)
  assert.equal(identifierProblem('gateway', ['1.2.3.4'], []), '')
  assert.equal(identifierProblem('gateway', [], ['3c:22:fb:12:34:56']), '')
  assert.equal(identifierProblem('socks5', [], []), '')
  assert.match(identifierProblem('http', Array.from({ length: 33 }, (_, i) => `10.0.0.${i + 1}`), []), /最多 32/)
  assert.match(identifierProblem('gateway', [], Array.from({ length: 17 }, () => 'x')), /最多 16/)
})

test('parseLanCidrs only accepts prefixes', () => {
  const r = parseLanCidrs(['192.168.1.5/24', '192.168.1.0/24', '10.0.0.0/8 172.16.0.0/12', '192.168.2.1'])
  assert.deepEqual(r.cidrs, ['192.168.1.0/24', '10.0.0.0/8', '172.16.0.0/12'])
  assert.equal(r.errors.length, 1)
  assert.match(r.errors[0], /网段形式/)
})

test('accessLabel / identifiersText / deviceSubtitle', () => {
  assert.equal(accessLabel('gateway'), '旁路由')
  assert.equal(accessLabel('http'), 'HTTP')
  assert.equal(accessLabel('socks5'), 'SOCKS5')
  assert.equal(identifiersText({ sourceIps: [], sourceMacs: [] }), '')
  assert.equal(identifiersText({ sourceIps: ['1.2.3.4'], sourceMacs: ['aa:bb:cc:dd:ee:f0'] }), '1.2.3.4、aa:bb:cc:dd:ee:f0')
  assert.equal(identifiersText({ sourceIps: ['1.2.3.4', '1.2.3.5', '1.2.3.6'] }), '1.2.3.4、1.2.3.5 等 3 个')
  assert.equal(deviceSubtitle({ access: 'gateway', username: 'tv', sourceIps: ['192.168.1.9'], sourceMacs: [] }), '192.168.1.9 · 旁路由')
  assert.equal(deviceSubtitle({ access: 'socks5', username: 'vm1', sourceIps: [], sourceMacs: [] }), 'vm1 · SOCKS5')
  assert.equal(deviceSubtitle({ access: 'http', username: 'vm1', sourceIps: ['10.0.0.2'] }), 'vm1 · HTTP + 旁路由')
})

test('gatewayServerIp prefers the server-detected IP, then a private IPv4', () => {
  const addrs = [
    { ip: 'fd00::5', interface: 'eth0', family: 'ipv6' as const, private: true },
    { ip: '203.0.113.9', interface: 'eth1', family: 'ipv4' as const, private: false },
    { ip: '192.168.1.5', interface: 'eth0', family: 'ipv4' as const, private: true },
  ]
  assert.equal(gatewayServerIp({ serverIp: '192.168.1.50' }, addrs), '192.168.1.50')
  assert.equal(gatewayServerIp({ serverIp: '' }, addrs), '192.168.1.5')
  assert.equal(gatewayServerIp(null, addrs.slice(0, 2)), '203.0.113.9')
  assert.equal(gatewayServerIp(undefined, []), '')
  assert.equal(guessRouterIp('192.168.31.20'), '192.168.31.1')
  assert.equal(guessRouterIp('fd00::1'), '')
})

test('guide builders put the server IP into every OS and router guide', () => {
  for (const os of GUIDE_OS) {
    const steps = gatewayGuideSteps(os.key, { serverIp: '192.168.1.5', clientIp: '192.168.1.37' })
    assert.ok(steps.length >= 3, os.key)
    const all = steps.map(s => `${s.text}\n${s.code ?? ''}`).join('\n')
    assert.ok(all.includes('192.168.1.5'), os.key)
  }
  for (const b of ROUTER_BRANDS) {
    const all = routerGuideSteps(b.key, '10.0.0.2').map(s => `${s.text}\n${s.code ?? ''}`).join('\n')
    assert.ok(all.includes('10.0.0.2'), b.key)
  }
  // placeholders when the IP is unknown
  assert.ok(gatewayGuideSteps('ios', { serverIp: '' }).some(s => s.text.includes('<服务器 IP>')))
  assert.ok(routerGuideSteps('openwrt', '192.168.1.5').some(s => s.code?.includes(`dhcp_option='3,192.168.1.5'`)))
})

test('client command snippets', () => {
  assert.equal(linuxGatewayCommands('192.168.1.5'), `sudo ip route replace default via 192.168.1.5\necho 'nameserver 192.168.1.5' | sudo tee /etc/resolv.conf`)
  assert.match(windowsGatewayCommands('192.168.1.5', '192.168.1.37'), /static 192\.168\.1\.37 255\.255\.255\.0 192\.168\.1\.5/)
  assert.match(windowsGatewayCommands('192.168.1.5'), /<本机 IP>/)
  assert.equal(macosGatewayCommands('192.168.1.5', '192.168.1.37', `Joe's Wi-Fi`).split('\n')[0], `networksetup -setmanual 'Joe'\\''s Wi-Fi' 192.168.1.37 255.255.255.0 192.168.1.5`)
})

function client(over: Partial<DiscoveredClient> = {}): DiscoveredClient {
  return { ip: '192.168.1.37', mac: '3C:22:FB:AA:BB:CC', hostname: '', vendor: '', firstSeen: '', lastSeen: '', connections: 2, upload: 1, download: 2, ...over }
}

test('discovered client → device draft', () => {
  assert.equal(discoveredName(client()), '设备 192.168.1.37')
  assert.equal(discoveredName(client({ hostname: ' tv-livingroom ' })), 'tv-livingroom')
  assert.deepEqual(discoveredDeviceInput(client(), 'node:3'), {
    name: '设备 192.168.1.37',
    note: '',
    access: 'gateway',
    username: '',
    password: '',
    defaultOutbound: 'node:3',
    enabled: true,
    rules: [],
    sourceIps: ['192.168.1.37'],
    sourceMacs: ['3c:22:fb:aa:bb:cc'],
  })
  const noMac = discoveredDeviceInput(client({ mac: '' }), undefined, ' 客厅电视 ')
  assert.equal(noMac.name, '客厅电视')
  assert.equal(noMac.defaultOutbound, 'direct')
  assert.deepEqual(noMac.sourceMacs, [])
  // a bogus MAC is dropped rather than sent
  assert.deepEqual(discoveredDeviceInput(client({ mac: 'ff:ff:ff:ff:ff:ff' })).sourceMacs, [])
})

test('unclaimedClients hides clients that already belong to a device', () => {
  const cs = [client(), client({ ip: '192.168.1.38', mac: 'aa:bb:cc:dd:ee:f0' }), client({ ip: '192.168.1.39', mac: '' })]
  const left = unclaimedClients(cs, [{ sourceIps: ['192.168.1.37'], sourceMacs: [] }, { sourceIps: [], sourceMacs: ['aa:bb:cc:dd:ee:f0'] }])
  assert.deepEqual(left.map(c => c.ip), ['192.168.1.39'])
})

test('gatewayTraffic', () => {
  const now = Date.parse('2026-11-28T12:00:00Z')
  const act = (o: Partial<DeviceActivity>) => ({ gatewayConnections: 0, gatewayLastSeen: null, ...o })
  assert.equal(gatewayTraffic(undefined, now), 'waiting')
  assert.equal(gatewayTraffic(act({ gatewayConnections: 2 }), now), 'seen')
  assert.equal(gatewayTraffic(act({ gatewayLastSeen: '2026-11-28T11:58:00Z' }), now), 'recent')
  assert.equal(gatewayTraffic(act({ gatewayLastSeen: '2026-11-28T11:50:00Z' }), now), 'waiting')
  assert.equal(gatewayTraffic(act({ gatewayLastSeen: '0001-01-01T00:00:00Z' }), now), 'waiting')
})

test('status / apply wording', () => {
  assert.deepEqual(gatewayStatusText(undefined), { tone: 'off', text: '未开启' })
  assert.deepEqual(gatewayStatusText({ enabled: true, active: true, error: '' }), { tone: 'ok', text: '运行中' })
  assert.equal(gatewayStatusText({ enabled: true, active: false, error: 'x' }).tone, 'warn')
  assert.equal(gatewayApplyWarning({}), null)
  assert.equal(gatewayApplyWarning({ gateway: { requested: true, active: true, error: '' } }), null)
  assert.equal(gatewayApplyWarning({ gateway: { requested: false, active: false, error: '' } }), null)
  assert.deepEqual(gatewayApplyWarning({ gateway: { requested: true, active: false, error: '旁路由未启用：主机检查未通过（IP 转发）' } })?.detail, '旁路由未启用：主机检查未通过（IP 转发）')
})

test('sortPreflight and splitFix', () => {
  const cs = [{ id: 'a', status: 'ok' }, { id: 'b', status: 'warn' }, { id: 'c', status: 'fail' }, { id: 'd', status: 'ok' }] as const
  assert.deepEqual(sortPreflight(cs).map(c => c.id), ['c', 'b', 'a', 'd'])
  const f = splitFix(`执行：echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system\n或重新运行 install.sh --gateway\nmodprobe tun`)
  assert.deepEqual(f.code, [`echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system`, 'modprobe tun'])
  assert.deepEqual(f.text, ['或重新运行 install.sh --gateway'])
})

test('gatewayCheckSuggestions maps the server errors', () => {
  assert.equal(gatewayCheckSuggestions('旁路由模式未开启')[0].action, 'gateway')
  assert.equal(gatewayCheckSuggestions('旁路由未生效：xx')[0].action, 'gateway')
  const s = gatewayCheckSuggestions('最近 5 分钟没有收到这台设备的流量：请确认它的网关和 DNS 都设为 192.168.1.5', '192.168.1.5')
  assert.ok(s[0].text.includes('192.168.1.5'))
  assert.ok(s.length >= 3)
})

test('formatBytes', () => {
  assert.equal(formatBytes(0), '0 B')
  assert.equal(formatBytes(512), '512 B')
  assert.equal(formatBytes(1536), '1.5 KB')
  assert.equal(formatBytes(88_000), '86 KB')
  assert.equal(formatBytes(5 * 1024 ** 3), '5.0 GB')
})

test('onboarding: 旁路由 needs no extra step (v0.8: optional host + 3 steps)', () => {
  const base = { publicHost: '', nodes: 1, devices: 1, checked: true, skipNodes: false }
  let s = checklistSteps(base)
  assert.deepEqual(s.map(x => x.key), ['node', 'device', 'check'])
  assert.equal(currentStep(s), -1)
  // a 旁路由 device that sent traffic counts as checked; nothing is done while health is bad
  s = checklistSteps({ ...base, blocked: true })
  assert.equal(currentStep(s), 2)
  assert.equal(checklistSteps({ ...base, needsHost: true })[0]!.key, 'host')
})

test('wizardDeviceInput carries identifiers and drops the password for gateway devices', () => {
  const route = { mode: 'direct-all' as const, node: undefined, packs: [], blockAds: false }
  const g = wizardDeviceInput({ ...emptyBasics('gateway'), name: ' 电视 ', password: 'secret', sourceIps: ['192.168.1.9'], sourceMacs: ['aa:bb:cc:dd:ee:f0'] }, route)
  assert.equal(g.access, 'gateway')
  assert.equal(g.password, '')
  assert.deepEqual(g.sourceIps, ['192.168.1.9'])
  assert.deepEqual(g.sourceMacs, ['aa:bb:cc:dd:ee:f0'])
  const p = wizardDeviceInput({ ...emptyBasics(), name: 'vm', password: 'pw12' }, route)
  assert.equal(p.password, 'pw12')
  assert.deepEqual(p.sourceIps, [])
})

test('cards: gateway checks keep their mode and read as traffic, not exit IP', async () => {
  const { checkText, toDeviceCheck } = await import('../src/utils/cards.ts')
  const c = toDeviceCheck({ ok: true, mode: 'gateway', exitIp: '', location: '', colo: '', latencyMs: 0, target: '', outbound: 'direct', reason: '', error: '' }, '2026-01-01T00:00:00Z')
  assert.equal(c.mode, 'gateway')
  assert.equal(checkText(c), '旁路由 · 最近有流量')
  assert.equal(checkText({ ...c, ok: false, error: '旁路由模式未开启' }), '旁路由模式未开启')
})

test('lanSubnetFor picks the LAN prefix containing the server IP', () => {
  assert.deepEqual(lanSubnetFor('10.0.3.7', ['192.168.1.0/24', '10.0.0.0/16']), { bits: 16, mask: '255.255.0.0', network: '10.0.0.0' })
  assert.deepEqual(lanSubnetFor('192.168.1.9', ['192.168.0.0/23']), { bits: 23, mask: '255.255.254.0', network: '192.168.0.0' })
  // narrowest wins
  assert.equal(lanSubnetFor('192.168.1.9', ['192.168.0.0/16', '192.168.1.0/24'])?.bits, 24)
  assert.equal(lanSubnetFor('172.16.0.2', ['192.168.1.0/24']), null)
  assert.equal(lanSubnetFor('', ['192.168.1.0/24']), null)
  assert.equal(lanSubnetFor('192.168.1.9', undefined), null)
  assert.equal(guessRouterIp('192.168.1.9', lanSubnetFor('192.168.1.9', ['192.168.0.0/23'])), '192.168.0.1')
  assert.equal(guessRouterIp('10.0.3.7', lanSubnetFor('10.0.3.7', ['10.0.0.0/16'])), '10.0.0.1')
})

test('guide uses the real LAN mask; /24 only as a labelled example', () => {
  const subnet = lanSubnetFor('10.0.3.7', ['10.0.0.0/16'])
  for (const os of ['windows', 'macos', 'ios', 'android', 'other'] as const) {
    const all = gatewayGuideSteps(os, { serverIp: '10.0.3.7', clientIp: '10.0.9.9', subnet }).map(s => `${s.text}\n${s.code ?? ''}`).join('\n')
    assert.ok(!all.includes('255.255.255.0'), os)
    assert.ok(!/前缀长度 24/.test(all), os)
    assert.ok(all.includes('255.255.0.0') || all.includes('前缀长度 16'), os)
  }
  assert.match(windowsGatewayCommands('10.0.3.7', '10.0.9.9', 'WLAN', '255.255.0.0'), /static 10\.0\.9\.9 255\.255\.0\.0 10\.0\.3\.7/)
  assert.match(macosGatewayCommands('10.0.3.7', '10.0.9.9', 'Wi-Fi', '255.255.0.0'), /10\.0\.9\.9 255\.255\.0\.0 10\.0\.3\.7/)
  // unknown subnet: the /24 is marked as an example
  const unk = gatewayGuideSteps('ios', { serverIp: '192.168.1.5' }).map(s => s.text).join('\n')
  assert.match(unk, /255\.255\.255\.0（示例/)
  // macOS: only 「手动」 (router field is not editable in 「使用 DHCP 并手动设定地址」)
  const mac = gatewayGuideSteps('macos', { serverIp: '192.168.1.5', subnet: lanSubnetFor('192.168.1.5', ['192.168.1.0/24']) }).map(s => s.text).join('\n')
  assert.ok(!mac.includes('使用 DHCP 并手动设定地址'))
  assert.ok(mac.includes('「手动」'))
})

test('splitFix on the real backend fix hints (internal/api/gateway_host.go)', () => {
  const fwd = splitFix(`执行：printf 'net.ipv4.ip_forward=1\\nnet.ipv6.conf.all.forwarding=1\\n' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system\n或重新运行 install.sh --gateway\nDocker（network_mode: host）：必须在宿主机上设置`)
  assert.deepEqual(fwd.code, [`printf 'net.ipv4.ip_forward=1\\nnet.ipv6.conf.all.forwarding=1\\n' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system`])
  assert.deepEqual(fwd.text, ['或重新运行 install.sh --gateway', 'Docker（network_mode: host）：必须在宿主机上设置'])

  const fw = splitFix('放行 sy-tun0 的转发：\nsudo iptables -I FORWARD -i sy-tun0 -j ACCEPT; sudo iptables -I FORWARD -o sy-tun0 -j ACCEPT\n装了 Docker 的主机请改用 DOCKER-USER 链（-I DOCKER-USER …）；ufw：sudo ufw route allow in on sy-tun0 && sudo ufw route allow out on sy-tun0\ninstall.sh --gateway 会自动配置')
  assert.deepEqual(fw.code, [
    'sudo iptables -I FORWARD -i sy-tun0 -j ACCEPT; sudo iptables -I FORWARD -o sy-tun0 -j ACCEPT',
    'sudo ufw route allow in on sy-tun0 && sudo ufw route allow out on sy-tun0',
  ])
  assert.deepEqual(fw.text, ['放行 sy-tun0 的转发：', '装了 Docker 的主机请改用 DOCKER-USER 链（-I DOCKER-USER …）；ufw：', 'install.sh --gateway 会自动配置'])

  const tun = splitFix('执行：sudo modprobe tun\nDocker：devices: ["/dev/net/tun:/dev/net/tun"]\nsystemd：DeviceAllow=/dev/net/tun rw（install.sh --gateway 会配置），且不要设置 PrivateDevices=yes')
  assert.deepEqual(tun.code, ['sudo modprobe tun'])
  assert.equal(tun.text.length, 2)

  const cap = splitFix('用 root 运行，或重新运行 install.sh --gateway（systemd 单元会加上 AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE）。\nDocker：cap_add: [NET_ADMIN]')
  assert.deepEqual(cap.code, [])
  assert.deepEqual(splitFix('sudo ./install.sh --gateway').code, ['sudo ./install.sh --gateway'])
})

test('wizardDeviceInput drops 旁路由 identifiers on the proxy path', () => {
  const route = { mode: 'proxy-all', node: 'direct', packs: [], blockAds: false } as const
  const b = { ...emptyBasics(), name: 'pc', sourceIps: ['192.168.1.37'], sourceMacs: ['3c:22:fb:aa:bb:cc'] }
  const proxy = wizardDeviceInput({ ...b, access: 'socks5' }, { ...route, packs: [] })
  assert.deepEqual(proxy.sourceIps, [])
  assert.deepEqual(proxy.sourceMacs, [])
  const gw = wizardDeviceInput({ ...b, access: 'gateway' }, { ...route, packs: [] })
  assert.deepEqual(gw.sourceIps, ['192.168.1.37'])
  assert.deepEqual(gw.sourceMacs, ['3c:22:fb:aa:bb:cc'])
})
