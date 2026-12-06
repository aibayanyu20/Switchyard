// v0.32 设备专用的规则方案: pure helpers of the device card, the editor's 「这台设备用哪个」 and the wording.
import type { PickCandidateLike } from '../src/utils/deviceProfile.ts'
import assert from 'node:assert/strict'
import { test } from 'node:test'
import {
  currentPick,
  isPrivate,
  pickFirst,
  pickOptionLabel,
  pickOptions,
  pickState,
  privateBanner,
  privateCaption,
  profileSelectOptions,
  shortTime,
  switchAwayConfirm,
} from '../src/utils/deviceProfile.ts'
import { layerHitText } from '../src/utils/layers.ts'
import { scopeTitle } from '../src/utils/requests.ts'
import { pageRuleLabel, profileMoved, profileReplaced, relabelFindings } from '../src/utils/ruleExit.ts'

const shared = (id: number, name: string, rules = 2) => ({ id, name, ownerDeviceId: null, rules: Array.from({ length: rules }, () => ({ enabled: true })) }) as any
const copy = { id: 9, name: '家用 · 我的电脑', ownerDeviceId: 3, ownerDeviceName: '我的电脑', copiedFromId: 1, copiedFromName: '家用', copiedAt: '2026-12-06T06:03:11Z', rules: [] } as any

test('isPrivate: an owner device makes a private copy', () => {
  assert.equal(isPrivate(copy), true)
  assert.equal(isPrivate(shared(1, '家用')), false)
  assert.equal(isPrivate({ ownerDeviceId: undefined }), false)
  assert.equal(isPrivate(null), false)
})

test('privateCaption / privateBanner: with and without the source', () => {
  assert.equal(privateCaption(copy, () => '12月6日 14:03'), '从「家用」复制于 12月6日 14:03')
  assert.equal(privateCaption({ ...copy, copiedAt: undefined }), '从「家用」复制')
  assert.equal(privateCaption({ ...copy, copiedFromId: null }), '从「家用」复制（原方案已删除）')
  assert.equal(privateBanner(copy), '这是「我的电脑」专用的方案，从「家用」复制；改动只影响这台设备')
  assert.equal(privateBanner({ ...copy, copiedFromId: null }), '这是「我的电脑」专用的方案，从「家用」复制（原方案已删除）；改动只影响这台设备')
  const t = shortTime(`${new Date().getFullYear()}-03-04T05:06:00`)
  assert.equal(t, '3月4日 05:06')
  assert.equal(shortTime('2019-03-04T05:06:00'), '2019年3月4日 05:06')
  assert.equal(shortTime(''), '')
  assert.equal(shortTime('nope'), '')
})

test('profileSelectOptions: shared only, the device\'s own copy first', () => {
  const list = [shared(1, '家用', 3), shared(2, '全部代理', 1), { ...copy, id: 10, ownerDeviceId: 4 }]
  assert.deepEqual(profileSelectOptions(list).map(o => o.label), ['不用规则方案', '家用（3 条规则）', '全部代理（1 条规则）'])
  assert.deepEqual(profileSelectOptions(list, copy).map(o => o.value), [9, 0, 1, 2])
  assert.equal(profileSelectOptions(list, copy)[0]!.label, '专用：家用 · 我的电脑')
  // a shared current profile is not repeated
  assert.deepEqual(profileSelectOptions(list, list[0]).map(o => o.value), [0, 1, 2])
})

test('switchAwayConfirm: names the copy that is deleted', () => {
  const a = switchAwayConfirm('家用 · 我的电脑', '全部代理')
  assert.equal(a.title, '换成「全部代理」？')
  assert.equal(a.content, '这台设备专用的「家用 · 我的电脑」会被删除，不能恢复。')
  assert.equal(switchAwayConfirm('家用 · 我的电脑', null).title, '不用规则方案？')
})

const cands: PickCandidateLike[] = [
  { member: 'group:1', exits: ['node:11', 'node:12'] },
  { member: 'node:5', exits: ['node:5'] },
  { member: 'direct', exits: [], fixed: 'direct' },
  { member: 'node:9', exits: [] },
  { member: 'node:14', byName: true, exits: ['node:14'] },
]
const g = { id: 2, name: 'AI', kind: 'select', members: ['group:1', 'node:5', 'direct', 'node:9'], include: ['美国'], exclude: [] } as any

test('pickFirst: moves a member first, inserts a by-name node, idempotent', () => {
  assert.deepEqual(pickFirst(g, 'direct').members, ['direct', 'group:1', 'node:5', 'node:9'])
  assert.deepEqual(pickFirst(g, 'node:14').members, ['node:14', 'group:1', 'node:5', 'direct', 'node:9'])
  assert.equal(pickFirst(g, 'group:1'), g)
  const twice = pickFirst(pickFirst(g, 'node:5'), 'node:5')
  assert.deepEqual(twice.members, ['node:5', 'group:1', 'direct', 'node:9'])
  assert.deepEqual(g.members, ['group:1', 'node:5', 'direct', 'node:9'], 'the input group is not changed')
  assert.equal(pickFirst(g, 'direct').include, g.include)
})

test('pickOptions / currentPick: the draft order, unusable skipped, by-name last', () => {
  assert.deepEqual(pickOptions(g, cands).map(o => [o.value, o.usable]), [['group:1', true], ['node:5', true], ['direct', true], ['node:9', false], ['node:14', true]])
  assert.equal(currentPick(g, cands), 'group:1')
  assert.equal(currentPick({ members: ['node:9', 'node:5'] }, cands), 'node:5')
  assert.equal(currentPick({ members: ['node:9'] }, cands), 'node:14')
  assert.equal(currentPick({ members: ['node:9'] }, cands.slice(0, 4)), undefined)
  // a member added in the draft (not in the saved picks) is what the device will try first
  assert.equal(currentPick({ members: ['node:77', 'node:5'] }, cands), 'node:77')
  // a by-name node moved first is not listed twice
  assert.deepEqual(pickOptions(pickFirst(g, 'node:14'), cands).map(o => o.value), ['node:14', 'group:1', 'node:5', 'direct', 'node:9'])
})

test('pickOptionLabel: exit arrow, by-name, no node, not saved yet', () => {
  const opts = pickOptions({ members: ['group:1', 'node:5', 'direct', 'node:9', 'node:77'] }, cands)
  const lbl = (i: number, text: string) => pickOptionLabel(opts[i]!, text, r => `<${r}>`)
  assert.deepEqual(lbl(0, '分组：美国'), { label: '分组：美国 → <node:11>', disabled: false })
  assert.deepEqual(lbl(1, '节点：香港'), { label: '节点：香港', disabled: false })
  assert.deepEqual(lbl(2, '直连'), { label: '直连', disabled: false })
  assert.deepEqual(lbl(3, '节点：坏的'), { label: '节点：坏的（没有可用节点）', disabled: true })
  assert.deepEqual(lbl(4, '节点：新的'), { label: '节点：新的（保存后可选）', disabled: true })
  assert.deepEqual(lbl(5, '节点：美国 03'), { label: '节点：美国 03（按名字加入）', disabled: false })
})

test('wording: a private copy is named as this device\'s own', () => {
  assert.equal(scopeTitle({ scope: 'profile', name: '家用 · pc', private: true }), '设备专用规则方案「家用 · pc」')
  assert.equal(scopeTitle({ scope: 'profile', name: '家用' }), '规则方案「家用」')
  assert.equal(layerHitText({ layer: 'profile', layerIndex: 0, ruleIndex: -1, source: { profileId: 9, profileName: '家用 · pc', profilePrivate: true } }), '命中这台设备专用的规则方案「家用 · pc」的第 1 条规则')
  assert.equal(layerHitText({ layer: 'profile', layerIndex: 0, ruleIndex: -1, source: { profileId: 1, profileName: '家用' } }), '命中规则方案「家用」的第 1 条规则')
})

// review r19: the picker follows the server's second attempt (model.SelectPicks / resolve)
test('pickState: a disabled node before 直连 / 拦截 is what the device uses', () => {
  const c: PickCandidateLike[] = [
    { member: 'node:6', exits: [], stopped: ['node:6'] },
    { member: 'direct', exits: [], fixed: 'direct' },
    { member: 'block', exits: [], fixed: 'block' },
    { member: 'node:3', exits: ['node:3'] },
    { member: 'node:404', exits: [] },
    { member: 'node:8', byName: true, exits: [], stopped: ['node:8'] },
  ]
  const at = (members: string[], cands = c) => pickState({ members }, cands)
  assert.deepEqual(at(['node:6', 'direct']), { member: 'node:6', stopped: true }, 'the review case: not 直连')
  assert.deepEqual(at(['direct', 'node:6']), { member: 'direct', stopped: false })
  assert.deepEqual(at(['block', 'node:6']), { member: 'block', stopped: false })
  assert.deepEqual(at(['node:6', 'direct', 'node:3']), { member: 'node:6', stopped: true })
  assert.deepEqual(at(['node:6', 'node:3', 'direct']), { member: 'node:3', stopped: false })
  assert.deepEqual(at(['node:404']), { member: 'node:8', stopped: true }, 'a disabled node the keywords add')
  assert.deepEqual(at(['node:404'], c.slice(0, 5)), { member: undefined, stopped: false })
  // a member added in the draft (unknown until saved) still counts as first
  assert.deepEqual(at(['node:77', 'node:6', 'direct']), { member: 'node:77', stopped: false })
  assert.equal(currentPick({ members: ['node:6', 'direct'] }, c), 'node:6')
  const opts = pickOptions({ members: ['node:6', 'node:404'] }, c)
  assert.deepEqual(pickOptionLabel(opts[0]!, '节点：停用', r => `<${r}>`), { label: '节点：停用（已停用）', disabled: true })
  assert.deepEqual(pickOptionLabel({ value: 'group:2', usable: false, candidate: { member: 'group:2', exits: [], stopped: ['node:6'] } }, '分组：坏', r => `<${r}>`), { label: '分组：坏 → <node:6>（已停用）', disabled: true })
  assert.deepEqual(pickOptionLabel(opts[1]!, '节点：没了', r => `<${r}>`), { label: '节点：没了（没有可用节点）', disabled: true })
})

test('体检 on a private copy: only its own rules are renumbered', () => {
  const n = { preCount: 0, postStart: 3, onlyProfile: true }
  assert.equal(pageRuleLabel({ layer: 'profile', index: 1, label: '方案规则 #2' }, n), '规则 #2')
  assert.equal(pageRuleLabel({ layer: 'global', index: 0, label: '全局规则 #1' }, n), '全局规则 #1', 'the server label, not a row of this page')
  assert.equal(pageRuleLabel({ layer: 'device', index: 0, label: '设备规则 #1' }, n), '设备规则 #1')
  const [f] = relabelFindings([{ rule: { layer: 'global', index: 4, label: '全局规则 #5' }, by: [{ layer: 'profile', index: 0, label: '方案规则 #1' }] }], n)
  assert.equal(f!.rule.label, '全局规则 #5')
  assert.equal(f!.by[0]!.label, '规则 #1')
})

test('stale editor: a renamed copy moved, a reused id is another profile', () => {
  const p = { updatedAt: 't1', excludeGlobal: [], name: '家用 · pc', createdAt: 'c1', ownerDeviceId: 3 }
  assert.equal(profileMoved(p, { ...p }), false)
  assert.equal(profileMoved(p, { ...p, name: '家用 · laptop' }), true)
  assert.equal(profileReplaced(p, { ...p }), false)
  assert.equal(profileReplaced(p, { ...p, createdAt: 'c2' }), true)
  assert.equal(profileReplaced(p, { ...p, ownerDeviceId: 4 }), true)
  assert.equal(profileReplaced(p, { ...p, ownerDeviceId: null }), true)
  assert.equal(profileReplaced({ createdAt: 'c1' }, { createdAt: 'c1', ownerDeviceId: null }), false, 'absent = shared')
})
