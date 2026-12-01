// v0.18 规则方案 page: exit adapter wiring, ProfileRule ↔ Rule, 按分组 board, 新建分组 from a picker,
// save errors and the draft / change counting.
import type { ProfileGroup, RuleProfile } from '../src/api/types.ts'
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import {
  exitBoard,
  exitKey,
  mapProfileProblem,
  mergeRuleWip,
  NEW_GROUP_OPTION,
  orderRules,
  pageProblemText,
  pageRuleLabel,
  profileBody,
  profileChanges,
  profileDraft,
  profileRuleToRule,
  relabelFindings,
  ruleToProfileRule,
  settlePendingGroup,
  subTargetTone,
} from '../src/utils/ruleExit.ts'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')

test('default adapter: the shared rules components keep the OutboundRef path when nothing is provided', () => {
  const row = src('components/rules/RuleListRow.vue')
  assert.match(row, /<OutboundTag v-else :value="rule\.outbound"/)
  assert.match(row, /exit \? exit\.describe\(.*\) : describeRule\(/)
  assert.match(row, /FailoverTags v-if="!exit && rule\.backups/)
  const editor = src('components/rules/RuleInlineEditor.vue')
  assert.match(editor, /<ActionPicker\s+v-else/)
  assert.match(editor, /exit\?\.required \?\? '请选择命中后怎么走'/)
  assert.match(editor, /context: exit\?\.warnContext \?\? props\.scope/)
  const smart = src('components/rules/SmartRuleInput.vue')
  assert.match(smart, /<slot name="action"/)
  assert.match(smart, /<ActionPicker v-else v-model:value="outbound" :context="context"/)
  // the adapter is injected with null as the default
  assert.match(src('utils/ruleExit.ts'), /inject\(KEY, null\)/)
  // only the profile page provides one
  assert.match(src('views/RuleProfileView.vue'), /provideExitAdapter\(/)
  for (const f of ['views/NodeRulesView.vue', 'views/GlobalRulesView.vue', 'views/DeviceDetailView.vue', 'components/rules/RulesWorkbench.vue'])
    assert.doesNotMatch(src(f), /provideExitAdapter/)
})

test('profile rule ↔ Rule keeps every field', () => {
  const p = { enabled: false, match: { domainSuffix: ['openai.com'] }, target: 'group:3' as const, note: 'AI' }
  const r = profileRuleToRule(p)
  assert.deepEqual(r, { id: 0, enabled: false, match: { domainSuffix: ['openai.com'] }, outbound: 'group:3', note: 'AI' })
  assert.deepEqual(ruleToProfileRule(r), p)
  // backups / stage never leak into the save body
  assert.deepEqual(ruleToProfileRule({ ...r, enabled: true }), { ...p, enabled: true })
  assert.equal(subTargetTone('direct'), 'ok')
  assert.equal(subTargetTone('drop'), 'bad')
  assert.equal(subTargetTone('group:1'), 'accent')
})

test('orderRules numbers 前置 → 本方案 → 后置, globals only when inherited', () => {
  const pre = [{ target: 'block', off: false }]
  const profile = [{ target: 'proxy', off: false }, { target: 'group:1', off: true }]
  const post = [{ target: 'direct', off: false }]
  const on = orderRules({ pre, profile, post, inheritGlobal: true })
  assert.deepEqual(on.map(r => [r.layer, r.index, r.n]), [['pre', 0, 1], ['profile', 0, 2], ['profile', 1, 3], ['post', 0, 4]])
  const off = orderRules({ pre, profile, post, inheritGlobal: false })
  assert.deepEqual(off.map(r => [r.layer, r.n]), [['profile', 1], ['profile', 2]])
})

test('exitBoard buckets by exit and keeps the order', () => {
  const ordered = orderRules({
    pre: [{ target: 'drop', off: false }],
    profile: [{ target: 'group:2', off: false }, { target: 'server:5', off: false }, { target: 'group:2', off: false }, { target: 'group:9', off: false }],
    post: [{ target: 'ext:1', off: false }, { target: 'direct', off: true }],
    inheritGlobal: true,
  })
  const cards = exitBoard(ordered, { groups: [{ id: 2 }, { id: 3 }], finalTarget: 'group:3' })
  assert.deepEqual(cards.map(c => c.key), ['proxy', 'group:2', 'group:3', 'server:5', 'ext:1', 'direct', 'block', 'group:9'])
  const g2 = cards.find(c => c.key === 'group:2')!
  assert.deepEqual(g2.rules.map(r => r.n), [2, 4])
  assert.equal(g2.custom, true)
  assert.equal(cards.find(c => c.key === 'group:3')!.isFinal, true)
  assert.equal(cards.find(c => c.key === 'group:3')!.rules.length, 0)
  assert.deepEqual(cards.find(c => c.key === 'block')!.rules.map(r => r.layer), ['pre'])
  assert.equal(exitKey('drop'), 'block')
  // 自动选择 only when used
  assert.ok(!cards.some(c => c.key === 'auto'))
  assert.ok(exitBoard(orderRules({ pre: [], profile: [{ target: 'auto', off: false }], post: [], inheritGlobal: false }), { groups: [], finalTarget: '' }).some(c => c.key === 'auto'))
})

test('新建分组 from a picker: assigned once the group is done and valid', () => {
  assert.notEqual(NEW_GROUP_OPTION, '')
  const pending = { groupId: 7, for: { kind: 'rule' as const, uid: 42 } }
  // another group closes: nothing happens
  assert.deepEqual(settlePendingGroup(pending, { groupId: 3, valid: true }), { assign: null, target: '', pending })
  // still invalid: keep waiting
  assert.deepEqual(settlePendingGroup(pending, { groupId: 7, valid: false }), { assign: null, target: '', pending })
  // done
  assert.deepEqual(settlePendingGroup(pending, { groupId: 7, valid: true }), { assign: { kind: 'rule', uid: 42 }, target: 'group:7', pending: null })
  // discarded / deleted
  assert.deepEqual(settlePendingGroup(pending, { groupId: 7, valid: true, removed: true }), { assign: null, target: '', pending: null })
  assert.deepEqual(settlePendingGroup(null, { groupId: 7, valid: true }), { assign: null, target: '', pending: null })
})

test('save errors map to rule / group rows', () => {
  assert.deepEqual(mapProfileProblem('规则 #3：至少填写一个条件'), { kind: 'rule', index: 2, rest: '至少填写一个条件' })
  assert.deepEqual(mapProfileProblem('分组 #1「AI」：名称和其他分组重复'), { kind: 'group', index: 0, rest: '名称和其他分组重复' })
  assert.deepEqual(mapProfileProblem('分组 #2：名称不能为空，最多 40 个字符'), { kind: 'group', index: 1, rest: '名称不能为空，最多 40 个字符' })
  assert.deepEqual(mapProfileProblem('最多排除 500 条全局规则'), { kind: null, index: -1, rest: '最多排除 500 条全局规则' })
})

const group = (id: number, name: string, members: string[] = ['proxy']): ProfileGroup => ({ id, name, kind: 'select', members, include: [], exclude: [] })
const saved: RuleProfile = {
  id: 1,
  name: '默认',
  inheritGlobal: true,
  excludeGlobal: [4, 2],
  finalTarget: '',
  rules: [
    { id: 11, enabled: true, match: { domainSuffix: ['a.com'] }, target: 'proxy', note: '' },
    { id: 12, enabled: true, match: { domainSuffix: ['b.com'] }, target: 'group:1', note: 'B' },
  ],
  groups: [group(1, 'AI'), group(2, '美国')],
  createdAt: '',
  updatedAt: '',
}

test('profile draft, body and change counting', () => {
  const d = profileDraft(saved)
  assert.deepEqual(d.excludeGlobal, [2, 4])
  assert.equal(profileChanges(profileDraft(saved), d), 0)
  // deep copies: editing the draft does not touch the profile
  d.groups[0]!.members.push('auto')
  assert.deepEqual(saved.groups[0]!.members, ['proxy'])

  const body = profileBody({ ...profileDraft(saved), name: '  默认  ' })
  assert.equal(body.name, '默认')
  assert.deepEqual(body.rules[1], { enabled: true, match: { domainSuffix: ['b.com'] }, target: 'group:1', note: 'B' })

  const cur = profileDraft(saved)
  cur.name = '新名字'
  cur.finalTarget = 'direct'
  cur.rules.unshift({ enabled: true, match: { domain: ['x.com'] }, target: 'direct', note: '' })
  cur.groups = [group(2, '美国'), group(1, 'AI', ['auto']), group(3, '新')]
  // name + final + 1 rule + edited AI + new group + reorder
  assert.equal(profileChanges(cur, profileDraft(saved)), 6)
  // removing a group counts once
  const less = profileDraft(saved)
  less.groups = [group(1, 'AI')]
  assert.equal(profileChanges(less, profileDraft(saved)), 1)

  const fresh = profileDraft(null)
  // v0.19: new profiles default to 防 DNS 泄露 on; saved ones without the field stay off
  assert.deepEqual(fresh, { name: '', inheritGlobal: true, finalTarget: '', excludeGlobal: [], rules: [], groups: [], geoipNoResolve: true })
  assert.equal(profileBody(fresh).geoipNoResolve, true)
  assert.equal(profileDraft(saved).geoipNoResolve, false)
  assert.equal(profileDraft({ ...saved, geoipNoResolve: true }).geoipNoResolve, true)
  const toggled = profileDraft(saved)
  toggled.geoipNoResolve = true
  assert.equal(profileChanges(toggled, profileDraft(saved)), 1)
  assert.equal(profileBody(toggled).geoipNoResolve, true)
})

test('page wiring: profile page replaces the dialogs; sidebar keeps 订阅 highlighted', () => {
  const panel = src('components/subscriptions/RuleProfilesPanel.vue')
  assert.match(panel, /name: 'rule-profile-new'/)
  assert.match(panel, /name: 'rule-profile', params/)
  assert.doesNotMatch(panel, /RuleProfileEditor/)
  assert.match(src('components/common/nav.ts'), /n === 'rule-profile' \|\| n === 'rule-profile-new'/)
  const select = src('components/subscriptions/SubTargetSelect.vue')
  assert.match(select, /allowNewGroup: false/)
})

test('体检 labels and save errors use the page numbering', () => {
  const n = { preCount: 2, postStart: 5 }
  assert.equal(pageRuleLabel({ layer: 'profile', index: 0, label: '方案规则 #1' }, n), '规则 #3')
  assert.equal(pageRuleLabel({ layer: 'global', index: 1, label: '全局规则 #2' }, n), '全局规则 #7')
  assert.equal(pageRuleLabel({ layer: 'pre', index: 1, label: '前置全局规则 #2' }, n), '前置全局规则 #2')
  const f = { kind: 'shadowed', rule: { layer: 'profile', index: 1, label: '方案规则 #2' }, by: [{ layer: 'pre', index: 0, label: '前置全局规则 #1' }, { layer: 'global', index: 0, label: '全局规则 #1' }] }
  const [out] = relabelFindings([f], n)
  assert.equal(out!.rule.label, '规则 #4')
  assert.deepEqual(out!.by.map(b => b.label), ['前置全局规则 #1', '全局规则 #6'])
  assert.equal(f.rule.label, '方案规则 #2', 'input untouched')
  assert.equal(pageProblemText('规则 #9：出口不存在', 2), '规则 #11：出口不存在')
  assert.equal(pageProblemText('名字已被使用', 2), '名字已被使用')
})

test('an open editor keeps its unfinished exit / note / enabled on the item', () => {
  const r = { id: 1, enabled: true, match: {}, outbound: 'proxy', note: '' } as any
  assert.deepEqual(mergeRuleWip(r, { outbound: 'group:3' as any, note: 'AI', enabled: false }), { ...r, outbound: 'group:3', note: 'AI', enabled: false })
  assert.equal(mergeRuleWip(r, { outbound: undefined, note: '', enabled: true }).outbound, 'proxy', 'no exit picked yet: keep the old one')
})

test('page wiring: review fixes stay in place', () => {
  const view = src('views/RuleProfileView.vue')
  const save = view.slice(view.indexOf('async function save()'))
  // 保存 before 完成 still hands the new group to whoever asked for it
  assert.ok(save.indexOf('if (pending)') >= 0 && save.indexOf('if (pending)') < save.indexOf('const badGroup'))
  // 体检 jump never flips the draft's 接上全局规则
  assert.doesNotMatch(view, /inheritGlobal\.value = true/)
  assert.match(view, /:findings="pageFindings"/)
  // board rows keyed by identity, not by position
  const board = src('components/subscriptions/profile/ProfileExitBoard.vue')
  assert.match(board, /:key="r\.item \? `u-\$\{r\.item\.uid\}`/)
  // the inline editor reports its unfinished fields
  assert.match(src('components/rules/RuleInlineEditor.vue'), /change: \[rule: Rule \| null, tree: CondGroup, problems: string\[\], wip: RuleWip\]/)
})
