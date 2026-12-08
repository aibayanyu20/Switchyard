// 旁路由 page tabs (v0.35): 检测与开启 | 接入设备 | 本地解析 | 网络 on ?tab=, one draft for the
// page, and the in-app links that land on the right tab. Pure helpers plus source checks (no Vue mounting).
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { ruleEditLink } from '../src/utils/configGraph.ts'
import { GATEWAY_TAB_FIELDS, GATEWAY_TABS, gatewayDirtyTabs, gatewayTabFrom, gatewayTabs } from '../src/utils/gateway.ts'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
const page = src('views/GatewayView.vue')
const tpl = page.slice(page.indexOf('<template>'), page.lastIndexOf('</template>'))

test('tabs: keys, labels and order; 本地解析 only on a server that knows it', () => {
  assert.deepEqual(GATEWAY_TABS.map(t => [t.key, t.label]), [['', '检测与开启'], ['devices', '接入设备'], ['dns', '本地解析'], ['network', '网络']])
  assert.deepEqual(gatewayTabs(true).map(t => t.key), ['', 'devices', 'dns', 'network'])
  assert.deepEqual(gatewayTabs(false).map(t => t.key), ['', 'devices', 'network'])
  // short labels: they must fit a 390px phone (the bar overflows into a menu past that)
  for (const t of GATEWAY_TABS)
    assert.ok(t.label.length <= 5, t.label)
})

test('?tab=: known keys only, everything else is the default tab', () => {
  assert.equal(gatewayTabFrom(undefined, true), '')
  assert.equal(gatewayTabFrom('', true), '')
  assert.equal(gatewayTabFrom('devices', true), 'devices')
  assert.equal(gatewayTabFrom('dns', true), 'dns')
  assert.equal(gatewayTabFrom('network', false), 'network')
  for (const bad of ['advanced', 'DNS', 'start', ' devices', ['devices'], 3, null])
    assert.equal(gatewayTabFrom(bad, true), '', String(bad))
  // an older server has no 本地解析: ?tab=dns falls back
  assert.equal(gatewayTabFrom('dns', false), '')
})

test('dirty tabs: each tab is dotted by its own draft fields only', () => {
  const saved = { unknownPolicy: 'allow', unknownOutbound: 'direct', lanCidrs: [], lanInterface: '', remoteDns: '', tunAddress: '', dnsIpv4Only: false, localDns: [] }
  assert.deepEqual([...gatewayDirtyTabs({ ...saved }, saved)], [])
  assert.deepEqual([...gatewayDirtyTabs({ ...saved, unknownOutbound: 'node:1' }, saved)], ['devices'])
  assert.deepEqual([...gatewayDirtyTabs({ ...saved, localDns: [{ domain: 'g', ips: '', note: '' }] }, saved)], ['dns'])
  assert.deepEqual([...gatewayDirtyTabs({ ...saved, lanCidrs: ['10.0.0.0/8'], dnsIpv4Only: true }, saved)], ['network'])
  assert.deepEqual([...gatewayDirtyTabs({ ...saved, unknownPolicy: 'block', tunAddress: '198.18.0.5/30' }, saved)].sort(), ['devices', 'network'])
  // every draft field belongs to exactly one tab
  const fields = Object.values(GATEWAY_TAB_FIELDS).flat()
  assert.deepEqual([...fields].sort(), Object.keys(saved).sort())
  const form = page.slice(page.indexOf('interface FormModel'), page.indexOf('function toForm'))
  for (const f of fields)
    assert.match(form, new RegExp(`\\n  ${f}: `), f)
})

test('GatewayView: tabs in the header, router.replace, the status badge on every tab', () => {
  assert.ok(page.includes(`gatewayTabFrom(route.query.tab, hasLocalDns.value)`))
  assert.match(page, /router\.replace\(\{ query: \{ \.\.\.route\.query, tab: t \|\| undefined \} \}\)/)
  assert.ok(!/router\.push\(/.test(page), 'tab switches never pile up history')
  const header = tpl.slice(tpl.indexOf('<PageHeader'), tpl.indexOf('</PageHeader>'))
  assert.ok(header.includes('<template v-if="showTabs" #tabs>'))
  assert.ok(header.includes('<a-tabs :active-key="tab || START_KEY" :items="tabItems"'))
  assert.ok(header.includes('@change="selectTab"'))
  assert.ok(header.includes('#title-extra'))
  for (const s of ['label="未开启"', 'label="已生效"', 'label="还没生效"'])
    assert.ok(header.includes(s), s)
  assert.ok(page.includes('const showTabs = computed(() => supported.value && !unsupportedOs.value)'))
  // the dot says it in words too
  assert.ok(page.includes(`'（有未保存的修改）'`) && page.includes(`class: 'sr-only'`))
  assert.ok(page.includes('gatewayTabs(hasLocalDns.value)'))
})

test('GatewayView: default tab = 主机检查 + 开启旁路由 + the next step; the other tab bodies', () => {
  const pane = (cond: string) => {
    const i = tpl.indexOf(`v-show="${cond}"`)
    assert.ok(i > 0, cond)
    return i
  }
  const start = pane(`tab === ''`)
  const devices = pane(`tab === 'devices'`)
  const dns = pane(`tab === 'dns'`)
  const network = pane(`tab === 'network'`)
  assert.ok(start < devices && devices < dns && dns < network, 'tab bodies in tab order')
  const first = tpl.slice(start, devices)
  assert.ok(first.includes('<PreflightList'))
  assert.ok(first.includes('title="开启旁路由"'))
  assert.ok(first.includes('aria-label="断网保护"') && first.includes('label="服务器 IP"'))
  assert.ok(first.includes('下一步：把设备接进来') && first.includes('去接入设备') && first.includes('@click="goDevices"'))
  assert.ok(first.includes('{{ nextStepHint }}'))
  // the caption says to finish the steps first while the gateway is off (a device pointed at it would lose internet)
  const hint = page.slice(page.indexOf('const nextStepHint'), page.indexOf('})', page.indexOf('const nextStepHint')))
  assert.ok(hint.includes('已添加 ${gatewayDevices.value.length} 台旁路由设备'))
  assert.ok(hint.indexOf('!enabled.value') > 0 && hint.includes('先完成上面两步、打开旁路由，再把设备接进来'))
  // the button that had focus is hidden by v-show: focus moves to the selected tab
  const go = page.slice(page.indexOf('async function goDevices'), page.indexOf('const nextStepHint'))
  assert.ok(go.indexOf(`selectTab('devices')`) < go.indexOf('nextTick()') && go.indexOf('nextTick()') < go.indexOf('.focus('))
  assert.ok(go.includes('[role="tab"][aria-selected="true"]'))
  const second = tpl.slice(devices, dns)
  assert.ok(second.includes('<GatewayGuide') && second.includes('<DiscoveredClients') && second.includes('已添加的旁路由设备'))
  assert.ok(second.includes('title="陌生设备怎么处理"') && second.includes('draft.unknownPolicy') && second.includes('draft.unknownOutbound'))
  // 发现的设备 polls: mounted only while its tab is shown; the forms stay mounted (v-show)
  assert.ok(second.includes(`<DiscoveredClients v-if="tab === 'devices'"`))
  assert.ok(tpl.slice(dns, network).includes('<LocalDnsField'))
  assert.ok(tpl.slice(dns - 40, dns).includes('v-if="hasLocalDns"'), 'no 本地解析 tab body on an older server')
  const fourth = tpl.slice(network)
  for (const s of ['title="网络"', '局域网网段', '局域网网卡', '防污染 DNS', '虚拟网卡地址', 'id="gw-dns-ipv4"'])
    assert.ok(fourth.includes(s), s)
  assert.ok(!page.includes('AdvancedSection') && !page.includes('advCount'))
  // the step rail on both step tabs, done marks kept
  assert.equal(tpl.split('<ol class="sy-gw-steps"').length - 1, 2)
  assert.equal(tpl.split('<CheckOutlined v-if="steps[').length - 1, 4)
})

test('GatewayView: one draft + one UnsavedBar for every tab; a 本地解析 problem opens its tab first', () => {
  assert.equal(page.split('useDraft(').length - 1, 1)
  assert.equal(page.split('<UnsavedBar').length - 1, 1)
  // the bar is outside the tab bodies (visible on every tab)
  assert.ok(tpl.indexOf('<UnsavedBar') > tpl.lastIndexOf('v-show="tab ==='))
  assert.ok(!page.includes('onBeforeRouteUpdate'), 'switching tabs never asks')
  const save = page.slice(page.indexOf('async function saveForm'), page.indexOf('function resetForm'))
  const sw = save.indexOf(`await selectTab('dns')`)
  const tick = save.indexOf('await nextTick()')
  const scroll = save.indexOf(`getElementById('gw-local-dns')?.scrollIntoView(`)
  assert.ok(sw > 0 && sw < tick && tick < scroll && scroll < save.indexOf('commit()'))
  assert.ok(save.includes('本地解析有填写不对的地方，改好后再保存'))
})

test('links land on the right tab', () => {
  const unknown = { subject: { kind: 'unknown' as const, id: 0, name: '其他设备' } }
  assert.deepEqual(ruleEditLink(unknown as never, { layer: 'default' })?.to, { name: 'gateway', query: { tab: 'devices' } })
  const dc = src('components/gateway/DiscoveredClients.vue')
  // 旁路由设置 (card header) and 查看全部 are about devices; 去开启 goes to the switch
  assert.equal(dc.split(`:to="{ name: 'gateway', query: { tab: 'devices' } }"`).length - 1, 2)
  assert.match(dc, /旁路由没有在运行，暂时发现不了设备。<RouterLink :to="\{ name: 'gateway' \}">/)
  const topo = src('components/topology/TopologyDetail.vue')
  assert.ok(topo.includes('<router-link v-else to="/gateway?tab=devices">'), '其他设备 → 接入设备')
  assert.ok(topo.includes(`<div v-if="inbound.id === 'gateway'">\n        <router-link to="/gateway">`), 'the inbound → the switch')
  // server finding links with a query are in-app paths (RouterLink parses ?tab=)
  assert.ok(src('utils/configCheck.ts').includes(`/^\\/(?!\\/)/.test(a.to) ? a.to : null`))
})
