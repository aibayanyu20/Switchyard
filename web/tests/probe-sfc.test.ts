// v0.31 我的服务器 probe dashboard: review fixes in the SFCs that unit tests of the utils cannot see.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'
import { PING_TIP_NOWRAP_MAX } from '../src/utils/probeDashboard.ts'

const root = join(dirname(fileURLToPath(import.meta.url)), '..')
const read = (rel: string) => readFileSync(join(root, rel), 'utf8')
const style = (src: string) => src.slice(src.indexOf('<style')).replace(/\/\*[\s\S]*?\*\//g, '')

test('ping strip: the 58px table size only applies to the compact (table) strip', () => {
  const css = style(read('src/components/servers/PingStrip.vue'))
  // every rule that sets width: 58px is scoped to .sy-ps-compact
  for (const m of css.matchAll(/([^{}]+)\{([^}]*)\}/g)) {
    if (/width:\s*58px/.test(m[2]!))
      assert.match(m[1]!.trim(), /^\.sy-ps-compact\s+\.sy-ps-strip$/, `58px rule on ${m[1]!.trim()}`)
  }
  // the card strip keeps its own height (18px) and is not flex: none
  const plain = [...css.matchAll(/(?:^|\n)\.sy-ps-strip\s*\{([^}]*)\}/g)].map(m => m[1]!)
  assert.equal(plain.length, 1)
  assert.match(plain[0]!, /height:\s*18px/)
  assert.doesNotMatch(plain[0]!, /flex:\s*none/)
})

test('meters: no progressbar (aria 0%) for a meter without a value', () => {
  const src = read('src/components/servers/ServerStatusBlock.vue')
  assert.match(src, /v-else-if="!hasValue\(m\)" class="sy-ssb-bar" aria-hidden="true"/)
  assert.match(src, /return m\.bar === 'fill' && m\.text !== '—'/)
  assert.match(src, /:aria-valuetext="m\.text"/)
})

test('favorite star: constant accessible name with the server name, state in aria-pressed', () => {
  const card = read('src/components/servers/ServerCard.vue')
  const table = read('src/components/servers/ServerTable.vue')
  assert.match(card, /:aria-pressed="!!favorite" :aria-label="`收藏 \$\{server\.name\}`"/)
  assert.match(table, /:aria-label="`收藏 \$\{record\.server\.name\}`"/)
  for (const src of [card, table])
    assert.doesNotMatch(src, /:aria-label="[^"]*取消收藏/)
})

test('polish: numbers mixed with Chinese use the body font, mono only for host:port', () => {
  for (const f of ['ServerCard', 'ServerStatusBlock', 'PingStrip', 'ProbeSummary', 'ServerTable']) {
    const src = read(`src/components/servers/${f}.vue`)
    const tpl = src.slice(0, src.indexOf('<style'))
    const monos = [...tpl.matchAll(/class="([^"]*\bmono\b[^"]*)"/g)]
    // the address line (card head / table name cell) is the only mono text
    for (const m of monos)
      assert.match(m[0], /truncate/, `${f}: ${m[0]}`)
    assert.ok(monos.length <= 1, `${f}: ${monos.length} mono`)
    assert.doesNotMatch(style(src), /font-family:\s*var\(--sy-font-mono\)/, f)
  }
  // 「未测速」 / 「超时」 (every card and row) and the filter-chip counts: the body font too
  assert.doesNotMatch(read('src/components/ui/LatencyBadge.vue'), /class="[^"]*\bmono\b/)
  for (const f of ['src/components/ui/LatencyBadge.vue', 'src/components/servers/ServerFilterChips.vue'])
    assert.doesNotMatch(style(read(f)), /font-family:\s*var\(--sy-font-mono\)/, f)
  assert.match(read('src/styles/global.css'), /\.sy-num \{\n {2}font-family: var\(--sy-font-body\);\n {2}font-variant-numeric: tabular-nums;/)
})

test('polish: the card chips are one line (one role chip, the rest behind 「+N」), cards on a subgrid', () => {
  const card = read('src/components/servers/ServerCard.vue')
  assert.match(card, /serverRoleChip\(s\)/)
  assert.doesNotMatch(card, /serverRoleChips/)
  const css = style(card)
  const chips = css.match(/\n\.sy-pc-chips \{([^}]*)\}/)![1]!
  assert.match(chips, /height: 22px/)
  assert.match(chips, /overflow: hidden/)
  assert.match(card, /<span class="sy-chip sy-pc-more"/)
  // six sections on the page grid's rows; no layout containment on the card (it disables subgrid)
  const pc = css.match(/\n\.sy-pc \{([^}]*)\}/)![1]!
  assert.match(pc, /grid-row: span 6/)
  assert.match(pc, /grid-template-rows: subgrid/)
  assert.doesNotMatch(pc, /container-type/)
  // neutral OS letter (no brand-coloured circle)
  assert.doesNotMatch(card, /#E95420|#A80030|<circle/)
  // the table shows the merged chip too
  assert.match(read('src/components/servers/ServerTable.vue'), /serverRoleChip\(record\.server\)/)
})

test('r13: fixed card layout — the meters and the three boxes are always there (「—」 without live data)', () => {
  // was: no live data = one hint line instead of the meters (the card height changed with the state)
  const block = read('src/components/servers/ServerStatusBlock.vue')
  assert.match(block, /<div v-for="m in meters" :key="m\.key" class="sy-ssb-m"/)
  assert.doesNotMatch(block, /flatMeters|sy-ssb-hint|v-if="data \|\| /)
  const card = read('src/components/servers/ServerCard.vue')
  assert.doesNotMatch(card, /const flat = |sy-pc-flat|sy-pc-boxgrid-one|<template v-if="!flat">/)
  // the ping panel is always drawn (a placeholder without a ping), one number line
  assert.match(card, /<PingStrip :ping="pingShown"/)
  assert.doesNotMatch(card, /<div v-if="ping" class="sy-pc-ping">/)
})
test('polish: the table fits 1440 (no fixed 1500px scroll), 剩余价值 explains its sort', () => {
  const t = read('src/components/servers/ServerTable.vue')
  assert.doesNotMatch(t, /x: 1500/)
  const widths = [...t.matchAll(/key: '(\w+)', width: (\d+)/g)].map(m => [m[1]!, Number(m[2])] as const)
  const sum = widths.reduce((n, [, w]) => n + w, 40)
  const noRate = sum - widths.find(([k]) => k === 'rate')![1]
  // ~1160px of content at a 1440 window (with the sider): everything but 实时 fits
  assert.ok(noRate <= 1160, `${noRate}`)
  assert.match(t, /title: '按币种分组排序，不换汇'/)
})

test('polish: the list count reads 「1 / 5」 while a filter or search narrows it', () => {
  const v = read('src/views/ServersView.vue')
  assert.match(v, /:count="narrowed \? filtered\.length : servers\.length"/)
  assert.match(v, /:total="narrowed \? servers\.length : undefined"/)
  assert.match(read('src/components/common/ListToolbar.vue'), /total !== undefined \? `\$\{count\} \/ \$\{total\}` : count/)
})

test('r12: 「+N」 is decided from chip widths (not the wrap), cards without live data stay on the subgrid', () => {
  const card = read('src/components/servers/ServerCard.vue')
  // reading the wrap back kept a chip hidden after the card got wider (the 「+N」 padding was still on)
  assert.doesNotMatch(card, /offsetTop/)
  assert.match(card, /const MORE_ROOM = 40/)
  assert.match(style(card), /\.sy-pc-chips-more \{ padding-right: 40px; \}/)
  // no flex column for the no-data card: it would leave the content on the footer line
  assert.doesNotMatch(style(card), /\.sy-pc-flat\s*(?:>\s*\.sy-pc-foot\s*)?\{/)
})

test('r12: table actions on one line, tick tooltip wraps between parts only', () => {
  const t = read('src/components/servers/ServerTable.vue')
  assert.match(t, /key: 'actions', width: 124/)
  assert.match(style(t), /\.sy-st-acts \{[^}]*white-space: nowrap/)
  const ps = read('src/components/servers/PingStrip.vue')
  assert.match(ps, /tipText\.value\.split\(' · '\)/)
  // short parts never wrap inside (v0.31.2: long reasons may, see below)
  assert.match(ps, /\? 'normal' : 'nowrap'/)
})

test('v0.31.2 fix: a tooltip part longer than one line wraps inside the 340 px box', () => {
  const ps = read('src/components/servers/PingStrip.vue')
  assert.match(ps, /maxWidth: '340px'/)
  assert.match(ps, /maxWidth: '100%', whiteSpace: tipWraps\(part\) \? 'normal' : 'nowrap', overflowWrap: 'anywhere'/)
  assert.match(ps, /return part\.length > PING_TIP_NOWRAP_MAX/)
  // short parts (连接超时, 58 ms, 丢包 0/3, 家里到中转 160 ms) stay on one line; the AllowTcpForwarding reason wraps
  assert.ok('家里到中转 160 ms'.length <= PING_TIP_NOWRAP_MAX)
  assert.ok('中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测'.length > PING_TIP_NOWRAP_MAX)
  // the help: phones have no mouse; v0.33 kind via: who dials the exit is said (pingViaHelp)
  assert.match(ps, /手机上点一下竖条/)
  assert.match(ps, /return pingViaHelp\(pingViaName\(p\), what, schedule, props\.viaReport\)/)
  const dash = read('src/utils/probeDashboard.ts')
  assert.match(dash, /「\$\{name\}」上的上报程序去连这台服务器/)
  assert.match(dash, /等主中转恢复上报后才会继续测/)
  assert.match(dash, /解析域名的时间/)
})

test('v0.31.2: the strip names the relay for kind via on one fixed line', () => {
  const ps = read('src/components/servers/PingStrip.vue')
  assert.match(ps, /const path = computed\(\(\) => pingPathLabel\(props\.ping\)\)/)
  assert.match(ps, /<span v-if="path" class="sy-ps-path[^"]*" :title="path">\{\{ path \}\}<\/span>/)
  assert.match(style(ps), /\.sy-ps-path \{[^}]*overflow: hidden;[^}]*text-overflow: ellipsis;[^}]*white-space: nowrap;/)
  // the help explains the path; a skipped round reads 没测成, not 无应答
  assert.match(ps, /p\.kind === 'via'/)
  assert.match(read('src/utils/probeDashboard.ts'), /家里 → \$\{name\} → 这台/)
  assert.match(ps, /return '没测成'/)
  // the table: the relay in the inline numbers' title (with the numbers in full: the loss part is
  // cut when the column is narrow, the 立即测 icon never spills into the next column)
  assert.match(ps, /class="sy-ps-inline sy-num" :title="inlineTitle"/)
  assert.match(ps, /if \(props\.ping\.kind === 'via'\)\s+parts\.push\(path\.value\)/)
  assert.match(style(ps), /\.sy-ps-inline \{[^}]*min-width: 0;/)
  assert.match(style(ps), /\.sy-ps-inline-loss \{[^}]*overflow: hidden;[^}]*text-overflow: ellipsis;/)
  assert.match(style(ps), /\.sy-ps-compact \.sy-ps-run \{ flex: none; \}/)
  const card = read('src/components/servers/ServerCard.vue')
  assert.match(card, /'没法经中转测'/)
})

test('r13: the card body renders no message lines; they are behind the alert icon', () => {
  const card = read('src/components/servers/ServerCard.vue')
  const tpl = card.slice(card.indexOf('<template>'), card.indexOf('<style'))
  // moved to cardAlerts: 未部署 guidance, the server's status message, 已离线 / 实时状态 errors
  assert.doesNotMatch(tpl, /未部署：点|server\.statusMessage|sy-pc-warnline/)
  assert.match(card, /cardAlerts\(\{ server: props\.server, probe: probe\.value/)
  assert.match(tpl, /<ServerAlerts :server-id="server\.id" :alerts="alerts" inline :busy="busy" :testing="testing" @action="onAlert" \/>/)
  // in the head right after the name, before the star
  assert.ok(tpl.indexOf('<ServerAlerts') > tpl.indexOf('class="sy-pc-name"') && tpl.indexOf('<ServerAlerts') < tpl.indexOf('sy-pc-star'))
  const block = read('src/components/servers/ServerStatusBlock.vue')
  assert.doesNotMatch(block.slice(block.indexOf('const props')), /已离线|实时状态：|正在连接服务器|采集失败|captionWarn/)
  const ps = read('src/components/servers/PingStrip.vue')
  assert.doesNotMatch(ps, /sy-ps-why-line|const why = /)
  // one line each: the number line under the strip, the latency row, the status slot
  assert.match(style(ps), /\.sy-ps-nums \{[^}]*flex-wrap: nowrap;[^}]*height: 18px;[^}]*overflow: hidden;/)
  const css = style(card)
  assert.match(css, /\.sy-pc-lat \{[^}]*flex-wrap: nowrap;[^}]*height: 20px;[^}]*overflow: hidden;/)
  assert.match(css, /\.sy-pc-slot \{[^}]*height: 20px;[^}]*overflow: hidden;/)
  assert.match(css, /\.sy-pc-idle \{[^}]*white-space: nowrap;[^}]*text-overflow: ellipsis;/)
  // the table: same icon in the name cell, no inline 采集失败
  const table = read('src/components/servers/ServerTable.vue')
  assert.match(table, /<ServerAlerts :server-id="record\.server\.id" :alerts="alertsOf\(record\)"/)
  assert.doesNotMatch(table.slice(table.indexOf('<template>')), /采集失败/)
})

test('r13: the alert icon is a real button with aria, shapes differ by level, no pulse with reduced motion', () => {
  const src = read('src/components/servers/ServerAlerts.vue')
  const tpl = src.slice(src.indexOf('<template>'), src.indexOf('<style'))
  assert.match(tpl, /<button\s+ref="btn"\s+type="button"/)
  assert.match(tpl, /:aria-label="label"/)
  assert.match(tpl, /aria-haspopup="dialog"/)
  assert.match(tpl, /:aria-expanded="open"/)
  assert.match(tpl, /:aria-describedby="descId"/)
  // the whole list is readable without opening it
  assert.match(tpl, /<span :id="descId" class="sr-only">/)
  // the list is a labelled dialog the button controls; the icon and an inline list share one wrapper
  assert.match(tpl, /<span v-if="alerts\.length" ref="wrap" class="sy-sa" @focusout="onFocusOut"/)
  assert.match(tpl, /class="sy-sa-pop" role="dialog" :aria-label="label"/)
  assert.match(tpl, /:aria-controls="open \? popId : undefined"/)
  // ✕ circle / ! triangle / i circle
  assert.match(src, /const ICON = \{ error: CloseCircleFilled, warning: WarningFilled, info: InfoCircleFilled \}/)
  // pulses only through alertsPulse (errors / warnings not opened yet); opening acknowledges
  assert.match(tpl, /'sy-sa-pulse': pulse/)
  assert.match(src, /alertsPulse\(props\.alerts, acks\.get\(props\.serverId\)\)/)
  assert.match(src, /acks\.set\(props\.serverId, props\.alerts\)/)
  assert.match(read('src/composables/useAlertAcks.ts'), /writeSeen\(store\(\), id, next\)/)
  // transform / opacity only, and none of it under prefers-reduced-motion
  const css = style(src)
  for (const m of css.matchAll(/@keyframes [\w-]+ \{([\s\S]*?)\n\}/g))
    assert.doesNotMatch(m[1]!, /(?:^|[\s{;])(?!transform|opacity)[a-z-]+:/, m[0])
  const reduced = css.slice(css.indexOf('@media (prefers-reduced-motion: reduce)'))
  assert.match(reduced, /\.sy-sa-pulse::before \{ animation: none;/)
  assert.match(reduced, /\.sy-sa-pulse \.sy-sa-btn-i \{ animation: none; \}/)
})

test('r13 fix: the alert list closes when it empties, toggles on click, reads on a dwell, closes on Tab away', () => {
  const src = read('src/components/servers/ServerAlerts.vue')
  // no message left: closed (it must not come back open and read by itself)
  assert.match(src, /watch\(\(\) => props\.alerts\.length, \(n\) => \{\s*if \(!n\)\s*close\(\)/)
  // a second click closes a list pinned by a click; Enter (detail 0) moves into the list
  assert.match(src, /if \(open\.value && openedBy\.value === 'click'\)\s*return close\(\)/)
  assert.match(src, /if \(e\.detail === 0\)\s*void focusInto\(\)/)
  // hover reads only after HOVER_READ_MS
  assert.match(src, /const HOVER_READ_MS = 600/)
  assert.match(src, /readTimer = setTimeout\(\(\) => open\.value && markRead\(\), HOVER_READ_MS\)/)
  // focus leaving both the icon and the list closes it
  assert.match(src, /function onFocusOut\(e: FocusEvent\)/)
  // the links follow the card's own disabled rules
  assert.match(src, /:disabled="off\(a\)"/)
  assert.match(read('src/components/servers/ServerTable.vue'), /:busy="!!record\.server\.activeJobId" :testing="testing\.has\(record\.server\.id\)"/)
  // a 12px gap to the screen edge on a phone
  assert.match(src, /root: \{ maxWidth: 'min\(364px, 100vw\)', paddingInline: '12px' \}/)
})

test('r13 fix: card details — 2 protocols + 「+N」, no repeated 未部署, calm dot with reduced motion', () => {
  const card = read('src/components/servers/ServerCard.vue')
  assert.match(card, /const LAT_SHOWN = 2/)
  assert.match(card, /v-for="p in latShown"/)
  assert.doesNotMatch(card, /'还没有部署'/)
  assert.match(card, /添加于 \$\{added\}/)
  assert.match(style(card), /@media \(prefers-reduced-motion: reduce\) \{\s*\.sy-pc-dot-wait \{ animation: none; \}/)
  const block = read('src/components/servers/ServerStatusBlock.vue')
  // the caption string stays empty without data (no 「—」 title); r14: the template draws a faint
  // placeholder instead of an empty line, so the gap under the bar matches the live state
  assert.doesNotMatch(block, /caption: '—'/)
  assert.match(block, /<div v-else class="sy-ssb-cap sy-ssb-cap-none" aria-hidden="true">\s*—\s*<\/div>/)
  assert.match(style(block), /\.sy-ssb-cap \{\s*height: 18px;/)
})

// ---- r14: one spacing rule, fixed section heights, nothing stretched ----
const rule = (css: string, sel: string) => {
  const m = css.match(new RegExp(`(?:^|\\n)${sel.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')} \\{([^}]*)\\}`))
  assert.ok(m, `no rule ${sel}`)
  return m[1]!
}

test('r14: card spacing is one scale (4 inside a block, 8 between panels, 12 between sections and around the card)', () => {
  const css = style(read('src/components/servers/ServerCard.vue'))
  assert.match(rule(css, '.sy-pc'), /padding: 12px;/)
  assert.match(css, /\.sy-pc > \* \+ \* \{ margin-top: 12px; \}/)
  assert.match(css, /\.sy-pc > \.sy-pc-foot \{ margin-top: 12px; \}/)
  assert.match(rule(css, '.sy-pc-top'), /gap: 4px;/)
  assert.match(rule(css, '.sy-pc-extra'), /gap: 4px;/)
  assert.match(rule(css, '.sy-pc-boxgrid'), /gap: 8px;/)
  // panels: 4px 8px around 18px lines (boxes 62, ping 70)
  assert.match(rule(css, '.sy-pc-box'), /padding: 4px 8px;[\s\S]*line-height: 18px;/)
  assert.match(rule(css, '.sy-pc-boxlabel'), /line-height: 18px;/)
  assert.match(rule(css, '.sy-pc-ping'), /padding: 4px 8px;/)
  assert.match(rule(css, '.sy-pc-foot'), /padding-top: 8px;/)
  // no stray steps of the old spacing (2 / 6 / 10 / 14) in the card's own boxes
  for (const sel of ['.sy-pc', '.sy-pc-top', '.sy-pc-chips', '.sy-pc-boxgrid', '.sy-pc-box', '.sy-pc-ping', '.sy-pc-extra', '.sy-pc-lat', '.sy-pc-foot'])
    assert.doesNotMatch(rule(css, sel), /(?:gap|margin(?:-top)?|padding(?:-top)?): (?:[^;]* )?(?:2|6|10|14)px/, sel)
  // meters: 8 between the rows, 4 inside a meter
  const ssb = style(read('src/components/servers/ServerStatusBlock.vue'))
  assert.match(rule(ssb, '.sy-ssb-grid'), /gap: 8px 12px;/)
  assert.match(rule(ssb, '.sy-ssb-m'), /gap: 4px;/)
})

test('r14: every card section has a fixed height sized to its own content', () => {
  const css = style(read('src/components/servers/ServerCard.vue'))
  // head 24 (the 27px small antdv buttons are brought to 24), address 18, chips 22, latency 20, status 20
  assert.match(rule(css, '.sy-pc-head'), /\bheight: 24px;/)
  assert.doesNotMatch(rule(css, '.sy-pc-head'), /min-height/)
  assert.match(css, /\.sy-pc-head > \.sy-pc-star\.ant-btn \{[^}]*width: 24px;[^}]*height: 24px;/)
  assert.match(rule(css, '.sy-pc-meta'), /height: 18px;[^}]*overflow: hidden;[^}]*white-space: nowrap;/)
  assert.match(rule(css, '.sy-pc-chips'), /height: 22px;/)
  assert.doesNotMatch(rule(css, '.sy-pc-chips'), /margin-top/)
  assert.match(rule(css, '.sy-pc-lat'), /height: 20px;/)
  assert.match(rule(css, '.sy-pc-slot'), /height: 20px;/)
  assert.match(css, /\.sy-pc-slot > :deep\(\.sy-jl\) \{ height: 20px; \}/)
  assert.match(css, /\.sy-pc-foot :deep\(\.ant-btn\.ant-btn-sm\) \{ height: 24px; \}/)
  // the job line in the card / table is the plain 20px line (the 部署 card keeps the panel)
  const jl = read('src/components/servers/ServerJobLine.vue')
  assert.match(rule(style(jl), '.sy-jl-plain'), /height: 20px;[^}]*padding: 0;[^}]*background: none;/)
  assert.match(read('src/components/servers/ServerTable.vue'), /<ServerJobLine :server="record\.server" plain /)
  assert.match(read('src/components/servers/detail/ServerJobSection.vue'), /<ServerJobLine :server="server" @open="show" \/>/)
})

test('r14: card text is one line — every chip capped with a title, a short 「有改动未部署」', () => {
  const card = read('src/components/servers/ServerCard.vue')
  const css = style(card)
  assert.match(css, /\.sy-pc-chips > \.sy-chip \{ flex: none; max-width: 144px; \}/)
  assert.equal([...card.matchAll(/:title="c\.title \?\? c\.text"/g)].length, 2)
  assert.match(card, /text: '有改动未部署', cls: 'sy-chip-warn', act: 'deploy'/)
  assert.doesNotMatch(card, /有改动未部署 · 立即部署/)
  for (const sel of ['.sy-pc-name', '.sy-pc-boxlabel', '.sy-pc-boxline', '.sy-pc-idle'])
    assert.match(rule(css, sel), /white-space: nowrap;[\s\S]*text-overflow: ellipsis;/, sel)
  // a narrow 到期 box: no cents from 1000 on (the full amount in the title)
  assert.match(card, /text: formatMoneyShort\(r\.currency, r\.amount\), title: `剩余价值 \$\{formatMoney\(r\.currency, r\.amount\)\}/)
})

test('r14: summary tiles are one fixed layout (label 20, number 32, sub 18), nothing wraps', () => {
  const src = read('src/components/servers/ProbeSummary.vue')
  const css = style(src)
  const tile = rule(css, '.sy-pt-tile')
  assert.match(tile, /grid-template-rows: 20px 32px 18px;/)
  assert.match(tile, /row-gap: 4px;/)
  assert.match(tile, /padding: 12px 16px;/)
  assert.doesNotMatch(tile, /min-height/)
  assert.match(rule(css, '.sy-pt-val'), /flex-wrap: nowrap;[\s\S]*white-space: nowrap;/)
  assert.match(rule(css, '.sy-pt-sub'), /text-overflow: ellipsis;\s*white-space: nowrap;/)
  assert.doesNotMatch(css, /line-clamp|margin-top: auto|flex-basis/)
  // 「/ total」 is on the sub line, not a wrapping part of the number line
  assert.doesNotMatch(src, /sy-pt-of|sy-pt-seg/)
  assert.match(src, /sub: `共 \$\{shortBytes\(total\)\} · \$\{onlineSub\}`/)
  // the 「¥」 has the number's 3px half-leading (it does not push the line to 34px)
  assert.match(rule(css, '.sy-pt-cur'), /font-size: 20px;\s*line-height: 26px;/)
  // phones: label 18 + number 24 in every tile
  assert.match(css, /@container \(max-width: 619px\) \{\s*\.sy-pt-tile \{\s*grid-template-rows: 18px 24px;/)
})

test('r14: page head — filter chips one line at every width, the search gives way before 全选 wraps', () => {
  const fc = style(read('src/components/servers/ServerFilterChips.vue'))
  assert.match(rule(fc, '.sy-fc'), /flex-wrap: nowrap;[\s\S]*overflow-x: auto;/)
  assert.doesNotMatch(fc, /@media|flex-wrap: wrap/)
  const lt = style(read('src/components/common/ListToolbar.vue'))
  assert.match(rule(lt, '.sy-lt-search'), /flex: 1 1 120px;[\s\S]*max-width: 240px;/)
  assert.doesNotMatch(rule(lt, '.sy-lt-search'), /(?:^|\s)width: 240px/)
  assert.match(rule(lt, '.sy-lt'), /margin-bottom: 12px;/)
  const view = read('src/views/ServersView.vue')
  assert.match(view, /<div class="sy-sv-listhead">\s*<ListToolbar/)
  assert.match(rule(style(view), '.sy-sv-listhead'), /gap: 8px;/)
})

test('r14: table rows are name + one 20px line (job line or address + role), whatever the state', () => {
  const t = read('src/components/servers/ServerTable.vue')
  const css = style(t)
  assert.match(rule(css, '.sy-st-name'), /height: 24px;/)
  assert.match(rule(css, '.sy-st-sub'), /height: 20px;[\s\S]*overflow: hidden;/)
  assert.match(css, /\.sy-st-sub > :deep\(\.sy-jl\) \+ \.sy-st-addr \{ display: none; \}/)
  assert.doesNotMatch(t, /sy-st-chips/)
})

test('r14 fix: the 节点测速 line never cuts a name to a letter, the table never clips the role chip', () => {
  const card = read('src/components/servers/ServerCard.vue')
  const css = style(card)
  // no squeezing weight on the second name: each name has a floor, a narrow card shows one protocol
  assert.doesNotMatch(css, /flex-shrink: 40/)
  assert.match(card, /:style="\{ minWidth: latMin\(p\.label\) \}"/)
  assert.match(css, /\.sy-pc-latitem \{ display: contents; \}/)
  assert.match(rule(css, '.sy-pc-extra'), /container-type: inline-size;/)
  assert.match(css, /@container \(max-width: 339px\) \{\s*\.sy-pc-latitem \+ \.sy-pc-latitem,\s*\.sy-pc-latmore-wide \{ display: none; \}\s*\.sy-pc-latmore-narrow \{ display: inline-flex; \}/)
  assert.match(card, /v-if="protocols\.length > 1" class="sy-chip sy-pc-latmore sy-pc-latmore-narrow"/)
  // table: the address gives way, the role chip keeps its width; the job line is the short one
  const t = read('src/components/servers/ServerTable.vue')
  const tcss = style(t)
  assert.match(rule(tcss, '.sy-st-role'), /flex: none;/)
  assert.match(tcss, /\.sy-st-addr > \.mono \{ flex: 0 1 auto; min-width: 0; \}/)
  assert.match(t, /<ServerJobLine :server="record\.server" plain compact /)
  assert.match(read('src/components/servers/ServerJobLine.vue'), /props\.compact \? jobLineShort\(lineJob\.value\)/)
  // phones: no empty spacer row in the toolbar when there is no extra slot
  assert.match(read('src/components/common/ListToolbar.vue'), /<template v-if="\$slots\.extra">\s*<span class="flex-1" \/>\s*<slot name="extra" \/>/)
  // the 剩余价值 tile's other currencies: no cents from 1000 on, like the 到期 box
  assert.match(read('src/components/servers/ProbeSummary.vue'), /`\+ \$\{formatMoneyShort\(x\.currency, x\.amount\)\}`/)
})
