import type { LibraryNewRule, LibrarySet, Rule } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { addPack, buildMode, getPack, hasPack, RULE_PACKS } from '../src/utils/presets.ts'
import { switchMode } from '../src/components/onboarding/onboarding.ts'
import { applyConversion, libraryRules, ruleSetItems, ruleSetSample, usesLegacySets } from '../src/utils/ruleLibrary.ts'

const r = (ruleSet: string[], outbound: Rule['outbound'] = 'node:1', extra: Partial<Rule> = {}): Rule => ({ id: 7, enabled: true, match: { ruleSet }, outbound, note: 'x', ...extra })
const catalog = [...readFileSync(new URL('../../internal/model/catalog_data.go', import.meta.url), 'utf8').matchAll(/Name: "(builtin-[a-z-]+)"/g)].map(m => m[1]!)

test('packs use categories that exist, in the catalogue order', () => {
  assert.equal(catalog.length, 17)
  const used = RULE_PACKS.flatMap(p => p.rules.flatMap(x => x.match.ruleSet ?? []))
  assert.ok(used.length >= 10)
  for (const n of used)
    assert.ok(catalog.includes(n), n)
  assert.deepEqual(used, [...used].sort((a, b) => catalog.indexOf(a) - catalog.indexOf(b)))
  // whatever the order they are added in
  let rules: Rule[] = [r(['mine'])]
  for (const p of [...RULE_PACKS].reverse())
    rules = addPack(rules, p, 'node:1')
  const order = rules.flatMap(x => x.match.ruleSet ?? []).filter(n => n !== 'mine')
  assert.deepEqual(order, used)
  assert.deepEqual(rules.slice(0, 3).map(x => x.note), ['局域网直连', 'x', '禁止 SMTP'])
  assert.equal(rules.at(-1)!.note, '国内 IP')
  assert.deepEqual(RULE_PACKS.reduce<Rule[]>((l, p) => addPack(l, p, 'node:1'), []).flatMap(x => x.match.ruleSet ?? []), used)
})

test('国内直连 goes before 游戏 and behind the rules the user made', () => {
  const notes = (l: Rule[]) => l.map(x => x.note)
  const mine = r(['mine'])
  const smart = buildMode('smart', { node: 'node:1' }).rules
  assert.deepEqual(notes(smart), ['局域网直连', '国内直连', '更多国内网站', '国内 IP'])
  assert.deepEqual(notes(addPack(smart, getPack('games')!, 'node:1')), ['局域网直连', '国内直连', '游戏', '更多国内网站', '国内 IP'])
  assert.deepEqual(notes(addPack([smart[0]!, mine], getPack('cn')!, 'direct')), ['局域网直连', 'x', '国内直连', '国内 IP'])
  const games = r(['builtin-games'], 'node:1', { note: '游戏' })
  assert.deepEqual(notes(addPack([smart[0]!, mine, games], getPack('cn')!, 'direct')), ['局域网直连', 'x', '国内直连', '游戏', '国内 IP'])
  // own rules behind a later pack keep winning over 国内直连
  const social = r(['builtin-social'], 'node:1', { note: '社交通讯' })
  const behind = [smart[0]!, social, mine]
  const full = addPack(behind, getPack('cn')!, 'direct')
  assert.deepEqual(notes(full), ['局域网直连', '社交通讯', 'x', '国内直连', '国内 IP'])
  const all = switchMode(full, 'node:1', 'proxy-all', null)
  assert.deepEqual(notes(switchMode(all.rules, all.defaultOutbound, 'smart', null).rules), ['局域网直连', '社交通讯', 'x', '国内直连', '更多国内网站', '国内 IP'])
  // a 国内 IP rule of the user at the top does not end the list
  const ip: Rule = { id: 3, enabled: true, match: { geoip: ['cn'] }, outbound: 'direct', note: 'ip' }
  const ai = r(['builtin-ai'], 'node:1', { note: 'AI 服务' })
  assert.deepEqual(notes(addPack([ip, mine, smart[0]!, ai], getPack('cn')!, 'direct')), ['ip', 'x', '局域网直连', 'AI 服务', '国内直连', '国内 IP'])
  assert.deepEqual(notes(addPack([ip, mine, smart[0]!, ai, social], getPack('cn-more')!, 'direct')).at(-1), '更多国内网站')
  // 禁止发邮件端口 leaves the user's mail server and the LAN alone
  const guarded = addPack([mine, ...smart], getPack('smtp')!, 'block')
  assert.deepEqual(notes(guarded), ['x', '局域网直连', '禁止 SMTP', '国内直连', '更多国内网站', '国内 IP'])
  assert.deepEqual(notes(addPack(guarded, getPack('ai')!, 'node:1')).slice(0, 4), ['x', '局域网直连', '禁止 SMTP', 'AI 服务'])
  // a device from before 更多国内网站 existed
  const old = smart.filter(x => x.note !== '更多国内网站')
  assert.equal(hasPack(old, getPack('cn-more')!), false)
  assert.deepEqual(notes(addPack(old, getPack('cn-more')!, 'direct')), notes(smart))
})

test('packs recognise a switched list by its categories', () => {
  // what 对比并切换 makes: the category names as notes, the user's own rule first
  const list = [r(['mine']), r(['builtin-lan'], 'direct', { note: '局域网与固定直连' }), r(['builtin-ai'], 'node:1', { note: 'AI 服务' }), r(['builtin-cn'], 'direct', { note: '国内网站' })]
  assert.deepEqual(['lan', 'ai', 'cn', 'google', 'ads'].map(k => hasPack(list, getPack(k)!)), [true, true, true, false, false])
  assert.equal(hasPack([r(['builtin-lan'], 'direct', { match: { ruleSet: ['builtin-lan'], invert: true } })], getPack('lan')!), false)
  // Google goes behind AI, never in front of it
  assert.deepEqual(addPack(list, getPack('google')!, 'node:1').map(x => x.note), ['x', '局域网与固定直连', 'AI 服务', 'Google', '国内网站'])
})

test('usesLegacySets', () => {
  assert.equal(usesLegacySets([r(['lib-ai'])]), true)
  assert.equal(usesLegacySets([r(['lib-direct-custom']), r(['builtin-ai']), r(['mine'])]), false)
  assert.equal(usesLegacySets([{ match: { ruleSet: ['lib-proxy'], network: 'udp' } }]), false) // same: more conditions
  assert.equal(usesLegacySets([{ match: { ruleSet: ['lib-proxy'], domain: [], network: '' } }]), true)
  assert.equal(usesLegacySets([{ match: { invert: true, ruleSet: ['lib-ai'] } }]), false) // cannot be converted
})

test('applyConversion keeps the exit, backups and stage of the old rule', () => {
  const old = [r(['mine'], 'direct'), r(['lib-ai', 'lib-proxy'], 'node:2', { backups: ['node:3'], stage: 'pre' })]
  const next: LibraryNewRule[] = [
    { from: 0, match: { ruleSet: ['mine'] }, note: '', enabled: true, target: 'direct' },
    { from: 1, category: 'builtin-ai', match: { ruleSet: ['builtin-ai'] }, note: 'AI 服务', enabled: true, target: 'node:2' },
  ]
  const out = applyConversion(old, next)
  assert.equal(out[0], old[0])
  assert.deepEqual(out[1], { id: 0, enabled: true, match: { ruleSet: ['builtin-ai'] }, outbound: 'node:2', note: 'AI 服务', backups: ['node:3'], stage: 'pre', replaces: 7 })
})

test('applyConversion keeps who skips a global rule', async () => {
  const { keepRuleIds } = await import('../src/utils/ruleStages.ts')
  const old = [r(['lib-ads', 'mine'], 'block', { id: 5 })]
  const out = applyConversion(old, [
    { from: 0, match: { ruleSet: ['mine'] }, note: '', enabled: true, target: 'block' },
    { from: 0, category: 'builtin-ads', match: { ruleSet: ['builtin-ads'] }, note: '广告与跟踪', enabled: true, target: 'block' },
  ])
  assert.deepEqual(out.map(x => [x.id, x.replaces]), [[5, undefined], [0, 5]])
  // through the code editor, which has neither
  const parsed = out.map(({ replaces: _, ...x }) => ({ ...x, id: 0 }))
  assert.deepEqual(keepRuleIds(parsed, [...out, ...old]).map(x => [x.id, x.replaces]), [[5, undefined], [0, 5]])
})

test('proxyPackKeys: only the packs the chips can remove', async () => {
  const { proxyPackKeys } = await import('../src/components/onboarding/onboarding.ts')
  assert.deepEqual(proxyPackKeys([r(['builtin-ai'], 'node:1', { note: 'AI 服务' }), r(['builtin-streaming'], 'direct', { note: 'x' })]), ['ai'])
})

test('libraryRules / samples', () => {
  const s = (name: string, order: number, suggest: LibrarySet['suggest']): LibrarySet => ({ name, label: name, desc: '', suggest, order, lists: [], count: 1, own: 0 })
  assert.equal(libraryRules([{ ...s('o', 1, 'direct'), optional: true }], () => 'direct')[0]!.enabled, false)
  const out = libraryRules([s('b', 2, 'block'), s('a', 1, 'ai')], x => (x === 'direct' || x === 'block' ? x : 'node:1'))
  assert.deepEqual(out.map(x => [x.note, x.outbound, x.enabled]), [['a', 'node:1', true], ['b', 'block', false], ['国内 IP', 'direct', true]])
  assert.deepEqual(ruleSetItems([{ domain: ['a.com'], logical: { mode: 'or', rules: [{ ipCidr: ['1.1.1.1/32'] }] } }]), ['a.com', '1.1.1.1/32'])
  assert.equal(ruleSetSample([{ domain: ['a', 'b'] }], 1), '共 2 条：a…')
})

test('skipPlace / ruleSetSections', async () => {
  const { ruleSetSections, skipPlace } = await import('../src/utils/ruleLibrary.ts')
  assert.equal(skipPlace(-1, 3), '不用处理')
  assert.equal(skipPlace(0, 3), '放在 #1 之前')
  assert.equal(skipPlace(2, 3), '放在 #2 和 #3 之间')
  assert.equal(skipPlace(3, 3), '放在 #3 之后')
  const sets = [
    { name: 'lib-ai', kind: 'inline' as const },
    { name: 'c1-02', kind: 'inline' as const, group: 'A', order: 2 },
    { name: 'mine', kind: 'inline' as const },
    { name: 'c1-01', kind: 'inline' as const, group: 'A', order: 1 },
    { name: 'c2-01', kind: 'inline' as const, group: 'B', order: 1 },
  ]
  const secs = ruleSetSections(sets)
  assert.deepEqual(secs.map(s => [s.kind, s.title, s.sets.map(x => x.name).join(',')]), [
    ['group', 'A', 'c1-01,c1-02'],
    ['group', 'B', 'c2-01'],
    ['other', '其它规则集', 'mine'],
    ['legacy', '旧的内置规则集（不再更新）', 'lib-ai'],
  ])
  assert.equal(ruleSetSections([{ name: 'x', kind: 'inline' as const }])[0]!.title, '')
})
