// r17 节点 page look: the pure helpers behind the tiles, group headers and filters, and the SFC
// rules unit tests of the helpers cannot see (fixed tile structure, colour only where it means something).
import type { Node } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { fitChipCount, groupNodesBySource, groupStats, groupSummary, groupSummaryText, latencyView, nodeMetaParts, nodeSourceKind, protocolChips, routeChip, securityLabel, shortNodeName, stateChips, tileChips, trafficOrder } from '../src/components/nodes/nodeUtils.ts'
import { nodeFilterCounts } from '../src/utils/cards.ts'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const read = (rel: string) => readFileSync(join(root, rel), 'utf8')
const style = (src: string) => src.slice(src.indexOf('<style')).replace(/\/\*[\s\S]*?\*\//g, '')
const rule = (css: string, sel: string) => {
  const i = css.indexOf(`${sel} {`)
  assert.ok(i >= 0, `no rule ${sel}`)
  return css.slice(i, css.indexOf('}', i))
}

function n(id: number, latencyMs: number | null, enabled = true, extra: Partial<Node> = {}): Node {
  return { id, name: `n${id}`, source: '', protocol: 'vless', server: 'x', port: 1, transport: '', security: '', outbound: {}, shareLink: '', enabled, latencyMs, latencyAt: null, createdAt: '', updatedAt: '', ...extra }
}

test('shortNodeName: cuts only a real 「<group> · 」 prefix, keeps every other name whole', () => {
  assert.equal(shortNodeName('搬瓦工美国加州 · Trojan', '搬瓦工美国加州'), 'Trojan')
  assert.equal(shortNodeName('美国动态家宽 · VLESS Reality · 直连', '美国动态家宽'), 'VLESS Reality · 直连')
  // no prefix (external, manual, renamed), an empty rest, a label that is only a prefix of a word
  assert.equal(shortNodeName('🇭🇰 香港 02', '某某机场 Pro'), '🇭🇰 香港 02')
  assert.equal(shortNodeName('家里备用 VLESS WS', '手动添加'), '家里备用 VLESS WS')
  assert.equal(shortNodeName('台湾 · ', '台湾'), '台湾 · ')
  assert.equal(shortNodeName('台湾节点 · SS2022', '台湾'), '台湾节点 · SS2022')
  assert.equal(shortNodeName('台湾节点 · SS2022', ''), '台湾节点 · SS2022')
  assert.equal(shortNodeName('台湾节点 · SS2022', undefined), '台湾节点 · SS2022')
})

test('groupStats / groupSummary: never empty, tone only on the meaningful part', () => {
  assert.deepEqual(groupStats([n(1, 300), n(2, -1), n(3, null), n(4, 50, false)]), { total: 4, enabled: 3, ok: 1, timeout: 1, untested: 1, disabled: 1, fastestMs: 300 })
  // all fine
  assert.deepEqual(groupSummary([n(1, 309), n(2, 324)]), [
    { key: 'count', value: '2 个' },
    { key: 'state', label: '可用', value: '2/2', tone: undefined, quiet: true },
    { key: 'fast', label: '最快', value: '309 ms', tone: 'warn' },
  ])
  // every node timed out: 「全部超时」 (the old header said only 「· 2 个」)
  assert.equal(groupSummaryText(groupSummary([n(1, -1), n(2, -1)])), '2 个 · 全部超时')
  assert.equal(groupSummary([n(1, -1), n(2, -1)])[1]!.tone, 'bad')
  // never tested
  assert.equal(groupSummaryText(groupSummary([n(1, null), n(2, null)])), '2 个 · 未测速')
  // some timed out: the 可用 count turns amber; disabled ones are a faint hint
  const mixed = groupSummary([n(1, 88), n(2, -1), n(3, 45), n(4, 1210), n(5, 92, false)])
  assert.equal(groupSummaryText(mixed), '5 个 · 可用 3/4 · 最快 45 ms · 1 个已停用')
  assert.equal(mixed.find(p => p.key === 'state')!.tone, 'warn')
  assert.equal(mixed.find(p => p.key === 'fast')!.tone, 'ok')
  assert.equal(mixed.find(p => p.key === 'off')!.tone, 'faint')
  // a phone leaves out only what says nothing new: never the warning or the fastest; 「5 个」 goes
  // when 「可用 3/4」 is shown (its 「/4」 says the size) so the group label keeps its room
  assert.deepEqual(mixed.filter(p => !p.quiet).map(p => p.key), ['state', 'fast'])
  // all fine: the count stays, the quiet 「可用 4/4」 goes
  assert.deepEqual(groupSummary([n(1, 309), n(2, 324)]).filter(p => !p.quiet).map(p => p.key), ['count', 'fast'])
  // nothing usable, some timed out, the rest untested: as bad as 全部超时 (not amber)
  const none = groupSummary([n(1, -1), n(2, null), n(3, null)])
  assert.equal(groupSummaryText(none), '3 个 · 可用 0/3')
  assert.equal(none.find(p => p.key === 'state')!.tone, 'bad')
  assert.equal(groupSummaryText(groupSummary([n(1, 10, false)])), '1 个 · 全部已停用')
  // groupNodesBySource keeps its shape (label, nodes, fastestMs)
  assert.deepEqual(Object.keys(groupNodesBySource([n(1, 1)])[0]!).sort(), ['fastestMs', 'label', 'nodes', 'source'])
})

test('nodeSourceKind: the group icon / 来源 cell', () => {
  assert.equal(nodeSourceKind({ serverId: 3, source: 'x' }), 'server')
  assert.equal(nodeSourceKind({ extSubId: 2, source: 'x' }), 'external')
  assert.equal(nodeSourceKind({ source: '' }), 'manual')
  assert.equal(nodeSourceKind({ source: 'sub.example.com' }), 'import')
})

test('chips: protocol / transport / security neutral, one casing; colour only for route and problems', () => {
  assert.equal(securityLabel('tls'), 'TLS')
  assert.equal(securityLabel('reality'), 'Reality')
  assert.equal(securityLabel(''), '')
  assert.deepEqual(protocolChips({ protocol: 'vless', transport: 'ws', security: 'tls' }).map(c => [c.text, c.tone]), [['vless', 'neutral'], ['ws', 'neutral'], ['TLS', 'neutral']])
  assert.deepEqual(protocolChips({ protocol: 'trojan', transport: '', security: 'reality' }).map(c => c.text), ['trojan', 'Reality'])
  const ready = { name: '搬瓦工美国加州', enabled: true, status: 'ready' }
  const via = { relayId: 5, serverId: 7, directTwin: false }
  assert.deepEqual(routeChip(via, ready, true), { key: 'route', text: '经 搬瓦工美国加州', tone: 'accent', title: '经 搬瓦工美国加州：先连 搬瓦工美国加州，再由它转到这台服务器' })
  assert.equal(routeChip(via, { ...ready, status: 'unreachable' }, true, '连不上')!.tone, 'warn')
  assert.equal(routeChip(via, { ...ready, enabled: false }, true)!.tone, 'neutral')
  assert.equal(routeChip(via, undefined, true)!.tone, 'bad')
  assert.equal(routeChip(via, undefined, false)!.tone, 'accent')
  // 直连: outlined, no hue (green meant 「fast」 elsewhere)
  assert.equal(routeChip({ relayId: null, serverId: 7, directTwin: true }, undefined, true)!.tone, 'plain')
  assert.equal(routeChip({ relayId: null, serverId: 7 }, undefined, true), null)
  // state: 已从订阅移除 wins over 已停用; the table leaves 已停用 to its switch
  assert.deepEqual(stateChips(n(1, 1, false, { extRemoved: true }), null).map(c => [c.text, c.tone]), [['已从订阅移除', 'warn']])
  assert.deepEqual(stateChips(n(1, 1, false), null).map(c => [c.text, c.tone]), [['已停用', 'neutral']])
  assert.deepEqual(stateChips(n(1, 1, false), null, { disabled: false }), [])
  // the tile's order: state, route, protocol chips, the rules link
  const route = routeChip(via, ready, true)
  assert.deepEqual(tileChips(n(1, 1, true, { protocol: 'vless', security: 'reality' }), route, 2).map(c => c.key), ['route', 'protocol', 'security', 'rules'])
  assert.equal(tileChips(n(1, 1), null, 2).at(-1)!.act, 'rules')
  assert.equal(tileChips(n(1, 1), null, 0).some(c => c.key === 'rules'), false)
  // no chip but the route / problem / rules ones has a hue
  for (const c of tileChips(n(1, 1, true, { protocol: 'hysteria2', transport: 'ws', security: 'tls' }), null, 0))
    assert.equal(c.tone, 'neutral')
})

test('fitChipCount: all when they fit the line, else what fits beside 「+N」', () => {
  assert.equal(fitChipCount([40, 40, 40], 128, 4, 36), 3)
  assert.equal(fitChipCount([40, 40, 40], 120, 4, 36), 2) // 40+4+40 = 84 = 120-36
  assert.equal(fitChipCount([40, 40, 40], 119, 4, 36), 1)
  assert.equal(fitChipCount([40, 40, 40, 40], 170, 4, 36), 3)
  assert.equal(fitChipCount([200], 100, 4, 36), 0)
  assert.equal(fitChipCount([], 100, 4, 36), 0)
})

test('latencyView: number + ms, 超时, 未测速, 「—」 when disabled, spinner while testing', () => {
  assert.deepEqual(latencyView(154), { state: 'ms', value: '154', tone: 'ok' })
  assert.deepEqual(latencyView(512), { state: 'ms', value: '512', tone: 'warn' })
  assert.deepEqual(latencyView(1210), { state: 'ms', value: '1210', tone: 'bad' })
  assert.deepEqual(latencyView(-1), { state: 'bad', value: '超时', tone: 'bad' })
  assert.deepEqual(latencyView(null), { state: 'none', value: '未测速', tone: 'faint' })
  // a disabled node shows no stale tone
  assert.deepEqual(latencyView(-1, { enabled: false }), { state: 'off', value: '—', tone: 'faint' })
  assert.equal(latencyView(92, { testing: true }).state, 'testing')
})

test('nodeMetaParts: use · today · rates (only above 0), else 测于', () => {
  const live = (down: number, up: number, conns: number, today: number) => ({ downRate: down, upRate: up, connections: conns, today: { up: 0, down: today } })
  assert.deepEqual(nodeMetaParts(1, live(0, 0, 3, 135 * 1024 * 1024), '3 小时前').map(p => p.text), ['1 台在用', '今日 135 MB', '3 个连接'])
  assert.deepEqual(nodeMetaParts(0, live(2.1 * 1024 * 1024, 96 * 1024, 4, 3.6 * 1024 ** 3), '').map(p => [p.key, p.text]), [['today', '今日 3.6 GB'], ['down', '2.1 MB/s'], ['up', '96 KB/s']])
  assert.deepEqual(nodeMetaParts(0, live(0, 0, 0, 0), '12 分钟前').map(p => p.text), ['测于 12 分钟前'])
  assert.deepEqual(nodeMetaParts(3, null, '12 分钟前').map(p => p.text), ['3 台在用'])
  // never an empty line (an untested, unused tile / table row looked broken)
  assert.deepEqual(nodeMetaParts(0, null, ''), [{ key: 'idle', text: '还没有设备用它' }])
})

test('trafficOrder: busiest first; ties keep the grouped order, enabled before disabled', () => {
  const base = [n(1, 1), n(2, 1, false), n(3, 1), n(4, 1), n(5, 1)]
  const today: Record<number, number> = { 4: 300, 5: 900, 2: 0 }
  assert.deepEqual(trafficOrder(base, x => today[x.id] ?? 0).map(x => x.id), [5, 4, 1, 3, 2])
  // a disabled node with traffic still sorts by its bytes
  assert.deepEqual(trafficOrder(base, x => (x.id === 2 ? 50 : 0)).map(x => x.id), [2, 1, 3, 4, 5])
  assert.deepEqual(trafficOrder([], () => 0), [])
})

test('nodeFilterCounts: what each status filter shows', () => {
  assert.deepEqual(nodeFilterCounts([n(1, 100), n(2, -1), n(3, null), n(4, 5, false), n(5, -1, false)]), { all: 5, ok: 1, timeout: 1, disabled: 2 })
})

test('r17 tile: three fixed lines, one chip line that never wraps, a meta line always reserved', () => {
  const card = read('src/components/nodes/NodeCard.vue')
  const css = style(card)
  assert.match(rule(css, '.nt'), /grid-template-rows: 24px 22px 18px;[\s\S]*row-gap: 4px;/)
  assert.match(rule(css, '.nt-chips'), /flex-wrap: nowrap;[\s\S]*height: 22px;[\s\S]*overflow: hidden;/)
  assert.doesNotMatch(css, /flex-wrap: wrap|max-height/)
  assert.match(rule(css, '.nt-meta'), /height: 18px;[\s\S]*overflow: hidden;[\s\S]*white-space: nowrap;/)
  // the meta line is not conditional; the old NodeRate line (mono, 0 B/s) is gone
  assert.match(card, /<div class="nt-meta sy-num">/)
  assert.doesNotMatch(card, /NodeRate|class="[^"]*\bmono\b/)
  // the checkbox always takes its room (no reflow of the name on hover)
  assert.doesNotMatch(css, /\.nt-check \{[^}]*display: none/)
  // hidden chips are behind 「+N」 with their names for screen readers
  assert.match(card, /:aria-label="`另外 \$\{hiddenKeys\.length\} 个：\$\{hiddenText\.join\('、'\)\}`"/)
  // the behaviour stays: the latency button tests, the name edits (full names in the labels)
  assert.match(card, /:aria-label="node\.enabled \? `测速 \$\{node\.name\}`/)
  assert.match(card, /@click\.stop="emit\('test'\)"/)
  assert.match(card, /:aria-label="`编辑 \$\{node\.name\}`"/)
  assert.match(card, /:aria-label="`选择 \$\{node\.name\}`"/)
  // no opacity on disabled tiles (it took the text below AA), no stripe (it read as the old thick border)
  assert.doesNotMatch(css, /opacity: \.55/)
  assert.doesNotMatch(css, /\.nt-off::before/)
  // chips behind 「+N」 are laid out (measured) but not drawn: with nowrap they used to show,
  // cut off, to the right of 「+N」; hidden they are also out of the tab order and the a11y tree
  assert.match(rule(css, '.nt-chip-hidden'), /visibility: hidden;/)
  assert.equal(card.split("{ 'nt-chip-hidden': hiddenKeys.includes(c.key) }").length - 1, 2)
  // 「+N」 opens its list on keyboard focus too
  assert.match(card, /<a-tooltip v-if="hiddenKeys\.length" :trigger="\['hover', 'focus'\]">/)
  // the 22px chip line clips: the focus ring goes inside the chip
  assert.match(rule(css, '.nt-chips :focus-visible'), /outline-offset: -2px;/)
  // no undefined tone class (faint → neutral)
  assert.match(card, /lat\.value\.tone === 'faint' \? 'neutral'/)
})

test('r17 colour rules: no per-protocol hue on tiles, the table or the import preview', () => {
  for (const f of ['src/components/nodes/NodeCard.vue', 'src/components/nodes/NodeTags.vue', 'src/components/nodes/NodeTable.vue']) {
    const src = read(f)
    assert.doesNotMatch(src, /protocolTone|sy-chip-signal|sy-chip-ok|nt-chip-ok/, f)
  }
  // problem chips keep fg text on the tinted ground (warn/ok/signal on their soft grounds are < 4.5:1 in light)
  const css = style(read('src/components/nodes/NodeCard.vue'))
  assert.match(rule(css, '.nt-chip-warn'), /color: var\(--sy-fg\);/)
  assert.match(rule(css, '.nt-chip-bad'), /color: var\(--sy-fg\);/)
  // the tile chips are the house .sy-chip (12px, 22px line), as on 我的服务器
  assert.match(read('src/components/nodes/NodeCard.vue'), /class="sy-chip nt-chip"/)
  // light theme: toned text (tile latency, header summary, table latency, the ↑ glyph) is drawn a
  // step darker, so amber / green reach 4.5:1 on white and the page background
  const light = /:root\[data-theme='light'\][^{]+\{ color: color-mix\(in srgb, var\(--(?:tone|sy-up)\) 80%, var\(--sy-fg\)\); \}/
  for (const f of ['src/components/nodes/NodeCard.vue', 'src/views/NodesView.vue', 'src/components/nodes/NodeTable.vue'])
    assert.match(style(read(f)), light, f)
})

test('r17 table: the tile\'s state chips (已停用 too), a protocol column wide enough for 「vmess ws TLS」', () => {
  const t = read('src/components/nodes/NodeTable.vue')
  assert.match(t, /return stateChips\(n, routeChip\(n, r, relays\.loaded, r \? relayStatusMeta\(r\.status\)\.label : ''\)\)\n/)
  assert.match(t, /\{ title: '协议', key: 'protocol', width: 164 \}/)
})

test('r17 page: grouped tiles show short names, toolbar → groups 16, header → tiles 8, counted filters', () => {
  const grid = read('src/components/nodes/NodeCardGrid.vue')
  assert.match(grid, /:short-name="groupLabel \? shortNodeName\(n\.name, groupLabel\) : undefined"/)
  const view = read('src/views/NodesView.vue')
  assert.match(view, /:group-label="g\.label"/)
  const css = style(view)
  assert.match(css, /\.sy-nv > \.sy-lt \{ margin-bottom: 0; \}/)
  assert.match(rule(css, '.sy-ng'), /gap: 8px;/)
  assert.match(rule(css, '.sy-ng-head'), /height: 28px;/)
  assert.match(view, /\{ label: '可用', value: 'ok', count: counts\.value\.ok \}/)
  assert.doesNotMatch(view, /显示 \{\{ filtered\.length \}\}/)
  // two CJK characters on a button: no automatic space (「测 速」): the batch bar's 测速 / 启用 /
  // 停用 / 删除, 设置 (relay popover) and each group's 测速
  assert.ok(view.split(':auto-insert-space="false"').length - 1 >= 6)
  assert.match(read('src/views/ServersView.vue'), /:auto-insert-space="false"[^\n]*@click="test\(\[\.\.\.selected\]\)"/)
  // the header lines up with the tiles at both ends; 测速 has the house focus ring and a disabled look
  assert.match(rule(css, '.sy-ng-head'), /padding-inline: 13px;/)
  assert.match(css, /\.sy-ng-test\.ant-btn:focus-visible \{ outline: 2px solid var\(--sy-accent\);/)
  assert.match(css, /\.sy-ng-test\.ant-btn:disabled \{ color: var\(--sy-faint\); \}/)
  // a phone: the label keeps a readable start, the summary gives way after it
  assert.match(css, /@container \(max-width: 480px\) \{[\s\S]*\.sy-ng-label \{ min-width: 0; \}[\s\S]*\.sy-ng-sum \{ max-width: calc\(100% - 134px\); min-width: 0; overflow: hidden; \}/)
  // 按今日流量: ties in the grouped order; the count keeps its room while filtering / searching
  assert.match(view, /trafficOrder\(groupNodesBySource\(base\)\.flatMap\(g => g\.nodes\)/)
  assert.match(view, /\n\s+reserve-count\n/)
  // the phone drawer: the sort select is full width like the other filters, 完成 has no gap
  assert.match(view, /<label v-if="phone" class="grid gap-1">\s*<span class="text-caption text-sy-muted">排序<\/span>\s*<a-select v-model:value="sortBy" :options="sortOptions" class="w-full" \/>/)
  const lt = read('src/components/common/ListToolbar.vue')
  assert.match(lt, /<a-button type="primary" block :auto-insert-space="false" @click="drawerOpen = false">/)
  assert.match(lt, /<span v-if="reserveCount" class="sy-lt-room" aria-hidden="true">\{\{ countRoom \}\}<\/span>/)
  assert.match(rule(style(lt), '.sy-lt-room'), /visibility: hidden;/)
  // the segment counts keep the room of the widest one (「全部 25」 → 「全部 0」 moved the row 11px)
  assert.match(lt, /min-width: \$\{countDigits\.value\}ch;/)
})

test('r17 phone header: no leading 「·」 when the first summary parts are quiet', () => {
  const view = read('src/views/NodesView.vue')
  assert.match(view, /const dotQuiet = \(parts: readonly SummaryPart\[\], i: number\) => !!parts\[i\]\?\.quiet \|\| parts\.slice\(0, i\)\.every\(p => p\.quiet\)/)
  assert.match(view, /class="sy-ng-dot" :class="\{ 'sy-ng-quiet': dotQuiet\(g\.summary, i\) \}"/)
})
