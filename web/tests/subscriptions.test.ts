import type { UsageSubscriberRow } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  ALERT_KIND_LABEL,
  alertLink,
  alertRef,
  bytesToGb,
  CLIENT_GUIDES,
  clientName,
  compareUsageRows,
  expiryText,
  gbToBytes,
  globalRuleTarget,
  intervalText,
  isSubTarget,
  quotaPercent,
  splitGlobalRules,
  subscriberScopeText,
  subscriberStatus,
  subTargetLabel,
  subTargetOptions,
  userinfoSummary,
  viaNodesHint,
  warningLayerText,
} from '../src/utils/subscriptions.ts'

test('GB conversion', () => {
  assert.equal(gbToBytes(1), 1024 ** 3)
  assert.equal(gbToBytes(0), 0)
  assert.equal(gbToBytes(null), 0)
  assert.equal(bytesToGb(gbToBytes(12.5)), 12.5)
  assert.equal(bytesToGb(0), 0)
})

test('subscriberStatus', () => {
  const now = Date.parse('2026-11-29T00:00:00Z')
  assert.equal(subscriberStatus({ enabled: false, pausedReason: '' }, now).label, '已停用')
  assert.equal(subscriberStatus({ enabled: true, pausedReason: 'quota' }, now).label, '已暂停（流量用完）')
  assert.equal(subscriberStatus({ enabled: true, pausedReason: 'expired' }, now).label, '已暂停（已到期）')
  assert.equal(subscriberStatus({ enabled: true, pausedReason: '', expiresAt: '2026-11-01T00:00:00Z' }, now).label, '已暂停（已到期）')
  assert.equal(subscriberStatus({ enabled: true, pausedReason: '', active: true, expiresAt: null }, now).label, '正常')
})

test('quotaPercent', () => {
  assert.equal(quotaPercent(5, 0), 0)
  assert.equal(quotaPercent(50, 100), 50)
  assert.equal(quotaPercent(500, 100), 100)
})

test('expiryText', () => {
  const now = Date.parse('2026-11-29T00:00:00Z')
  assert.equal(expiryText(null, now).left, '长期有效')
  assert.equal(expiryText('2026-11-28T00:00:00Z', now).left, '已到期')
  assert.equal(expiryText('2026-12-02T00:00:00Z', now).left, '还剩 3 天')
  assert.equal(expiryText('2026-12-02T00:00:00Z', now).tone, 'warn')
})

test('subTargetLabel', () => {
  const names = { server: (id: number) => (id === 1 ? '东京' : undefined), ext: (id: number) => (id === 2 ? '机场' : undefined) }
  assert.equal(subTargetLabel('proxy'), '节点选择')
  assert.equal(subTargetLabel('auto'), '自动选择')
  assert.equal(subTargetLabel('drop'), '丢弃')
  assert.equal(subTargetLabel('server:1', names), '服务器：东京')
  assert.equal(subTargetLabel('ext:2', names), '外部订阅：机场')
  assert.equal(subTargetLabel('ext:9', names), '外部订阅：#9（已删除）')
  assert.equal(subTargetLabel(''), '自动')
  assert.ok(isSubTarget('server:3'))
  assert.ok(!isSubTarget('node:3'))
})

test('subTargetOptions groups', () => {
  const g = subTargetOptions([{ id: 1, name: 'A' }], [], { auto: true })
  assert.equal(g.length, 2)
  assert.equal(g[0]!.options[0]!.value, '')
  assert.equal(g[1]!.options[0]!.value, 'server:1')
  assert.equal(subTargetOptions([], []).length, 1)
})

test('clientName', () => {
  assert.equal(clientName('clash-verge/v2.0.0'), 'Clash Verge')
  assert.equal(clientName('Shadowrocket/2070 CFNetwork'), 'Shadowrocket')
  assert.equal(clientName('Quantumult%20X/1.4'), 'Quantumult X')
  assert.equal(clientName('SFI/1.10 (sing-box 1.10)'), 'sing-box')
  assert.equal(clientName(''), '')
})

test('userinfoSummary / intervalText / warningLayerText / alertRef', () => {
  assert.equal(userinfoSummary(null), null)
  const u = userinfoSummary({ upload: 1, download: 3, total: 8, expire: 0 })!
  assert.equal(u.used, 4)
  assert.equal(u.pct, 50)
  assert.equal(u.expire, '')
  assert.equal(intervalText(720), '每 12 小时')
  assert.equal(intervalText(1440), '每 1 天')
  assert.equal(intervalText(90), '每 90 分钟')
  assert.equal(warningLayerText('profile', 2), '规则方案 #3')
  assert.equal(warningLayerText('pre', 0), '前置全局规则 #1')
  assert.equal(warningLayerText('global', 1), '全局规则 #2')
  assert.equal(warningLayerText('external:4', 0, () => 'X'), '外部订阅「X」 #1')
  assert.equal(warningLayerText('', -1), '')
  assert.deepEqual(alertRef('server:2/trojan'), { kind: 'server', id: 2 })
  assert.deepEqual(alertRef('bogus'), { kind: '', id: 0 })
  // r20: 连接记录暂停保存 (长期保存 paused) → the 连接 page
  assert.deepEqual(alertRef('connlog'), { kind: 'connlog', id: 0 })
  assert.deepEqual(alertLink('connlog'), { path: '/connections', query: { tab: 'closed' } })
  assert.equal(ALERT_KIND_LABEL.connlog_paused, '连接记录暂停保存')
})

test('compareUsageRows puts nulls last', () => {
  const row = (name: string, lastActive: string | null): UsageSubscriberRow => ({
    id: 1, name, enabled: true, active: true, pausedReason: '', quotaBytes: 0, periodStart: '', periodUsed: 0, rangeUp: 0, rangeDown: 0,
    expiresAt: null, lastActive, peakIps24h: 0, fetchIps24h: 0, lastFetchAt: null, lastFetchUa: '',
  })
  const rows = [row('b', null), row('a', '2026-11-01T00:00:00Z'), row('c', '2026-11-02T00:00:00Z')]
  rows.sort((x, y) => compareUsageRows(x, y, 'lastActive'))
  assert.deepEqual(rows.map(r => r.name), ['a', 'c', 'b'])
})

test('globalRuleTarget / splitGlobalRules (v0.11)', () => {
  const nodes: Record<number, { serverId?: number | null, extSubId?: number | null }> = { 1: { serverId: 7 }, 2: { extSubId: 3 }, 3: {} }
  const node = (id: number) => nodes[id]
  assert.equal(globalRuleTarget('direct', node), 'direct')
  assert.equal(globalRuleTarget('block', node), 'block')
  assert.equal(globalRuleTarget('drop', node), 'drop')
  assert.equal(globalRuleTarget('node:1', node), 'server:7')
  assert.equal(globalRuleTarget('node:2', node), 'ext:3')
  assert.equal(globalRuleTarget('node:3', node), 'proxy')
  assert.equal(globalRuleTarget('node:9', node), 'proxy')
  assert.equal(globalRuleTarget('relay:4', node), 'proxy')

  const { pre, post } = splitGlobalRules([{ stage: 'pre' as const }, { stage: '' as const }, {}, { stage: 'pre' as const }])
  assert.deepEqual(pre.map(x => x.n), [1, 2])
  assert.deepEqual(post.map(x => x.n), [1, 2])
  assert.equal(splitGlobalRules([]).pre.length, 0)
})

test('nodes behind a relay: what each client does', () => {
  assert.deepEqual(CLIENT_GUIDES.filter(g => g.chain).map(g => g.key), ['clash', 'singbox'])
  const guide = (key: string) => CLIENT_GUIDES.find(g => g.key === key)!
  const text = (key: string, v: Parameters<typeof viaNodesHint>[1]) => viaNodesHint(guide(key), v)
  assert.equal(text('quanx', { viaNodeCount: 0 }), null)
  assert.equal(text('quanx', {}), null)
  // no chains: the 转发端口 of the relay
  assert.deepEqual(text('quanx', { viaNodeCount: 2 }), { type: 'info', text: '有 2 个节点要经由中转：Quantumult X 会连中转的「转发端口」，由中转转到出口服务器。' })
  assert.match(text('shadowrocket', { viaNodeCount: 1, viaFwdPending: ['香港'] })!.text, /「香港」还没有部署给 Shadowrocket（小火箭） 用的转发端口/)
  assert.match(text('quanx', { viaNodeCount: 1, viaFwdPending: ['东京'], viaFwdNoPort: ['香港'] })!.text, /「香港」没有空闲端口给 Quantumult X 转发.*NAT 端口/)
  assert.equal(text('quanx', { viaNodeCount: 1, viaPending: ['香港'] })!.type, 'info') // the 订阅中转 is for Clash / sing-box
  assert.deepEqual(text('clash', { viaNodeCount: 1, viaPending: [], viaNoPort: [], viaDirect: { singbox: 1 } }), { type: 'info', text: '有 1 个节点要经由中转，这个客户端会自动先连中转。' })
  assert.match(text('clash', { viaNodeCount: 1, viaPending: ['香港', '东京'] })!.text, /「香港」「东京」还没有/)
  assert.match(text('clash', { viaNodeCount: 1, viaPending: ['东京'], viaNoPort: ['香港'] })!.text, /「香港」没有空闲端口/)
  const part = text('singbox', { viaNodeCount: 3, viaDirect: { singbox: 1 } })!
  assert.equal(part.type, 'warning')
  assert.match(part.text, /其中 1 个.*sing-box/)
  assert.equal(text('clash', { viaNodeCount: 1, viaFwdPending: ['香港'] })!.type, 'info') // Clash chains
})

test('nodes behind a relay: the kept direct twins (保留直连节点) are no warning', () => {
  const guide = (key: string) => CLIENT_GUIDES.find(g => g.key === key)!
  const text = (key: string, v: Parameters<typeof viaNodesHint>[1]) => viaNodesHint(guide(key), v)
  assert.deepEqual(text('clash', { viaNodeCount: 2, viaKeepDirect: 2 }), { type: 'info', text: '有 2 个节点要经由中转，这个客户端会自动先连中转。另外还各有一个名字后面带「直连」的节点，直接连服务器，不需要中转的地方可以手动选它。' })
  assert.match(text('quanx', { viaNodeCount: 3, viaKeepDirect: 1 })!.text, /转发端口.*另外其中 1 个还各有一个名字后面带「直连」的节点/)
  assert.doesNotMatch(text('quanx', { viaNodeCount: 3, viaKeepDirect: 0 })!.text, /直连/)
  // VLESS + ShadowTLS: ShadowTLS has no 转发端口, so clients without chains get one twin, not two
  const st = { viaNodeCount: 2, viaKeepDirect: 2, viaKeepDirectFwd: 1 }
  assert.match(text('shadowrocket', st)!.text, /另外其中 1 个还各有/)
  assert.match(text('clash', st)!.text, /另外还各有/)
  assert.doesNotMatch(text('quanx', { viaNodeCount: 2, viaKeepDirect: 2, viaKeepDirectFwd: 0 })!.text, /直连/)
  // a real fallback still warns, without the twins
  const w = text('quanx', { viaNodeCount: 1, viaKeepDirect: 1, viaFwdPending: ['香港'] })!
  assert.equal(w.type, 'warning')
  assert.doesNotMatch(w.text, /「直连」/)
})

test('v0.31 额外中转 in the client hint', () => {
  const guide = (key: string) => CLIENT_GUIDES.find(g => g.key === key)!
  const text = (key: string, v: Parameters<typeof viaNodesHint>[1]) => viaNodesHint(guide(key), v)
  assert.match(text('clash', { viaNodeCount: 2, viaAltNodes: 2 })!.text, /自动先连中转。另有 2 个节点经过额外中转（名字后面带「· 经 …」），只在手动选择时使用。$/)
  // no chains: the extra relays without their 转发端口 are named; a warning, the main text stays
  const qx = text('quanx', { viaNodeCount: 2, viaAltNodes: 2, viaAltFwdMissing: ['丽萨美国'] })!
  assert.equal(qx.type, 'warning')
  assert.match(qx.text, /会连中转的「转发端口」.*另有 2 个节点经过额外中转.*经「丽萨美国」的节点暂时不在 Shadowrocket、Quantumult X 和分享链接里（等它部署完成后更新订阅/)
  // no free port: a deploy alone does not help
  const np = text('quanx', { viaNodeCount: 2, viaAltNodes: 2, viaAltFwdNoPort: ['丽萨美国'] })!
  assert.match(np.text, /经「丽萨美国」的节点暂时不在 Shadowrocket.*没有空闲端口.*NAT 端口.*放行的端口区间/)
  assert.doesNotMatch(np.text, /等它部署完成/)
  // Clash chains: the 转发端口 do not matter
  const cl = text('clash', { viaNodeCount: 2, viaAltNodes: 2, viaAltFwdMissing: ['丽萨美国'], viaAltFwdNoPort: ['X'] })!
  assert.equal(cl.type, 'info')
  assert.doesNotMatch(cl.text, /暂时不在/)
  // an extra relay that is not ready: its nodes are left out, never 「直接连接」; the main relay is fine
  for (const v of [{ viaAltPending: ['丽萨美国'] }, { viaAltNoPort: ['丽萨美国'] }]) {
    const h = text('clash', { viaNodeCount: 2, viaAltNodes: 2, ...v })!
    assert.equal(h.type, 'warning')
    assert.match(h.text, /^有 2 个节点要经由中转，这个客户端会自动先连中转。.*经「丽萨美国」的节点暂时不在订阅里/)
    assert.doesNotMatch(h.text, /直接连接/)
  }
  // the alt lists only count with alts
  assert.equal(text('clash', { viaNodeCount: 2, viaAltPending: ['丽萨美国'] })!.type, 'info')
  // a warning keeps the extra text; nothing without alts
  assert.match(text('clash', { viaNodeCount: 2, viaPending: ['丽萨美国'], viaAltNodes: 1 })!.text, /还没有给订阅准备好.*另有 1 个节点经过额外中转/)
  assert.doesNotMatch(text('clash', { viaNodeCount: 2 })!.text, /额外中转/)
})

test('subscriberScopeText: 全部服务器 / N 台服务器 / N 个节点 / 没有节点', () => {
  assert.equal(subscriberScopeText({ allServers: true, serverCount: 3 }), '全部服务器')
  assert.equal(subscriberScopeText({ allServers: true, serverCount: 3, pickNodes: true, nodeIds: [1] }), '全部服务器', 'allServers wins')
  assert.equal(subscriberScopeText({ allServers: false, serverCount: 2 }), '2 台服务器')
  assert.equal(subscriberScopeText({ allServers: false, serverCount: 2, pickNodes: false, nodeIds: [] }), '2 台服务器')
  assert.equal(subscriberScopeText({ allServers: false, serverCount: 2, pickNodes: true, nodeIds: [4, 5, 6] }), '3 个节点')
  assert.equal(subscriberScopeText({ allServers: false, serverCount: 0, pickNodes: true, nodeIds: [] }), '没有节点')
  assert.equal(subscriberScopeText({ allServers: false, serverCount: 0, pickNodes: true }), '没有节点')
})

test('Quantumult X: the config goes to 配置文件 → 下载, the node list is a separate link', () => {
  const qx = CLIENT_GUIDES.find(g => g.key === 'quanx')!
  assert.deepEqual(qx.links, [{ kind: 'quanx', label: '配置链接' }, { kind: 'quanx-nodes', label: '节点订阅（可选）' }])
  assert.match(qx.steps[0]!, /配置文件.*下载.*配置链接.*不要加到「节点」→「引用（订阅）」.*response invalid/)
  assert.match(qx.steps.at(-1)!, /引用（订阅）.*节点订阅/)
})
