import type { SimResult } from '../src/api/types.ts'
import type { SimLookup } from '../src/utils/simFlow.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import { fitText, layoutSimFlow, reasonWhy, SIM_SLOTS, splitTargets, targetLabel, textWidth } from '../src/utils/simFlow.ts'

const look: SimLookup = {
  outboundLabel: ref => ({ 'direct': '直连', 'block': '拦截', 'node:1': '香港 01', 'node:2': '东京', 'relay:5': '广州中转' } as Record<string, string>)[ref] ?? ref,
  node: id => ({ 1: { name: '香港 01', server: 'hk.example.com', protocol: 'vless' }, 2: { name: '东京', server: '1.2.3.4', protocol: 'trojan', serverName: '我的东京' } } as Record<number, any>)[id],
  relay: id => (id === 5 ? { name: '广州中转', host: 'gz.example.com' } : undefined),
}

function res(p: Partial<SimResult>): SimResult {
  return { target: 'x', via: 'proxy', host: 'x', port: 443, isIp: false, ruleIndex: -1, outbound: 'direct', reason: '无规则命中，使用默认出口', uncertain: [], layer: 'default', layerIndex: -1, effectiveIndex: -1, uncertainEffective: [], ...p } as SimResult
}

test('layoutSimFlow: shared boxes, per-target paths, optional columns', () => {
  const results = [
    res({ target: 'chatgpt.com', host: 'chatgpt.com', outbound: 'node:1', layer: 'global', layerIndex: 2, effectiveIndex: 5, reason: '命中全局规则 #3：域名后缀 "chatgpt.com"' }),
    res({ target: 'openai.com', host: 'openai.com', outbound: 'node:1', layer: 'global', layerIndex: 2, effectiveIndex: 5, reason: '命中全局规则 #3：域名后缀 "openai.com"' }),
    res({ target: 'ads.example', host: 'ads.example', outbound: 'block', layer: 'device', layerIndex: 0, effectiveIndex: 0, reason: '命中规则 #1：geosite:ads' }),
    res({ target: 'example.org:8080', host: 'example.org', port: 8080, uncertainEffective: [3] }),
  ]
  const f = layoutSimFlow(results, '我的电脑', 'proxy', look)
  assert.deepEqual(f.cols.map(c => c.col), ['target', 'entry', 'rule', 'outbound', 'exit'])
  const ids = f.boxes.map(b => b.id)
  // one entry box, one shared rule box for the two global hits, one outbound box for node:1
  assert.equal(ids.filter(i => i === 'entry').length, 1)
  assert.deepEqual(f.boxes.find(b => b.id === 'rule:5')!.targets, [0, 1])
  assert.deepEqual(f.boxes.find(b => b.id === 'out:node:1')!.targets, [0, 1])
  assert.equal(f.boxes.find(b => b.id === 'out:block')!.tone, 'bad')
  assert.equal(f.boxes.find(b => b.id === 'exit:host:hk.example.com')!.label, 'hk.example.com')
  // blocked path ends at the outbound column; others reach the exit
  assert.deepEqual(f.paths[2]!.boxes, ['t:2', 'entry', 'rule:0', 'out:block'])
  assert.equal(f.paths[2]!.blocked, true)
  assert.equal(f.paths[3]!.uncertain, true)
  assert.equal(f.boxes.find(b => b.id === 't:3')!.tone, 'warn')
  assert.equal(f.boxes.find(b => b.id === 't:3')!.label, 'example.org:8080')
  // parallel paths through a shared box are offset
  const y0 = /C[^ ]+ [^ ]+ [\d.]+,([\d.]+)$/.exec(f.paths[0]!.d.split(' M')[1]!)
  const y1 = /C[^ ]+ [^ ]+ [\d.]+,([\d.]+)$/.exec(f.paths[1]!.d.split(' M')[1]!)
  assert.notEqual(y0?.[1], y1?.[1])
  assert.deepEqual(f.paths.map(p => p.slot), [0, 1, 2, 3])
  for (const b of f.boxes)
    assert.ok(b.y >= 0 && b.y + b.h <= f.height, `${b.id} inside`)
})

test('layoutSimFlow: relay column and self-hosted exits', () => {
  const f = layoutSimFlow([
    res({ outbound: 'node:2', relayId: 5, layer: 'device', layerIndex: 0, effectiveIndex: 0, reason: '命中规则 #1：x' }),
    res({ outbound: 'relay:5', relayId: 5, layer: 'device', layerIndex: 1, effectiveIndex: 1, reason: '命中规则 #2：y' }),
  ], 'pc', 'gateway', look)
  assert.deepEqual(f.cols.map(c => c.col), ['target', 'entry', 'rule', 'outbound', 'relay', 'exit'])
  assert.deepEqual(f.paths[0]!.boxes.slice(3), ['out:node:2', 'relay:5', 'exit:server:我的东京'])
  // relay:N exits straight from the relay: no relay hop
  assert.deepEqual(f.paths[1]!.boxes.slice(3), ['out:relay:5', 'exit:relay:5'])
  assert.equal(f.boxes.find(b => b.id === 'entry')!.sub, '旁路由')
})

test('layoutSimFlow: all blocked → no exit column; builtin rule', () => {
  const f = layoutSimFlow([res({ outbound: 'block', layer: 'builtin', reason: '目标为本机回环地址：出于安全…' })], 'pc', 'proxy', look)
  assert.deepEqual(f.cols.map(c => c.col), ['target', 'entry', 'rule', 'outbound'])
  assert.equal(f.boxes.find(b => b.col === 'rule')!.sub, '目标为本机回环地址')
})

test('splitTargets / targetLabel / reasonWhy / fitText', () => {
  assert.deepEqual(splitTargets(' a.com, b.com\nA.com  c.com；d.com').targets, ['a.com', 'b.com', 'c.com', 'd.com'])
  const many = splitTargets(Array.from({ length: 11 }, (_, i) => `h${i}.com`).join(' '))
  assert.equal(many.targets.length, SIM_SLOTS)
  assert.equal(many.dropped, 3)
  assert.equal(targetLabel({ host: '2001:db8::1', port: 53, target: '' }), '[2001:db8::1]:53')
  assert.equal(targetLabel({ host: 'a.com', port: 443, target: '' }), 'a.com')
  assert.equal(reasonWhy('命中全局规则 #3：域名后缀 "x"；#2 依赖 geosite，按未命中处理'), '域名后缀 "x"')
  assert.equal(reasonWhy('命中全局规则 #4：geosite:openai（域名后缀 "chatgpt.com"）（目标为域名，前面规则中的 IP 段 / GeoIP / 局域网地址条件不会匹配：服务端不做 DNS 解析）'), 'geosite:openai（域名后缀 "chatgpt.com"）')
  const s = fitText('一个非常非常非常长的规则说明文字', 80)
  assert.ok(s.endsWith('…') && textWidth(s) <= 80)
  assert.equal(fitText('short', 80), 'short')
})

test('layoutSimFlow: shared rule box with different matched conditions', () => {
  const f = layoutSimFlow([
    res({ outbound: 'node:1', layer: 'global', layerIndex: 0, effectiveIndex: 3, why: '域名后缀 "google.com"', reason: '命中全局规则 #1：域名后缀 "google.com"' }),
    res({ outbound: 'node:1', layer: 'global', layerIndex: 0, effectiveIndex: 3, why: '域名后缀 "youtube.com"', reason: '命中全局规则 #1：域名后缀 "youtube.com"' }),
    res({ outbound: 'node:1', layer: 'node', layerIndex: 0, effectiveIndex: 0, source: { nodeName: '香港：IPLC' }, why: '域名 "a.com"', reason: '命中节点「香港：IPLC」规则 #1：域名 "a.com"' }),
  ], 'pc', 'proxy', look)
  const shared = f.boxes.find(b => b.id === 'rule:3')!
  assert.equal(shared.sub, '2 个网址命中')
  assert.ok(shared.title.includes('google.com') && shared.title.includes('youtube.com'))
  // server-provided why wins over parsing (names may contain '：')
  assert.equal(f.boxes.find(b => b.id === 'rule:0')!.sub, '域名 "a.com"')
})
