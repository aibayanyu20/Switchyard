// v0.32 设备专用的规则方案: source checks of the wiring (which components use which list, what is
// confirmed before the server deletes a private copy, what the editor hides for one).
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')

test('device card: copy / recopy / revert, confirm before a private copy is dropped', () => {
  const card = src('components/device/DeviceProfileCard.vue')
  for (const s of ['复制一份给这台设备单独改', '重新从「', '改回共享的「', '设备专用', '改这个方案会影响所有用它的设备'])
    assert.ok(card.includes(s), s)
  // the 入口 is per device and not part of the profile (item 8)
  assert.match(card, /这台设备怎么接入（代理账号或旁路由地址）在「接入」里，每台设备各自设置，不受方案影响/)
  assert.ok(card.includes('subs.sharedProfiles'), 'the select offers shared profiles only')
  assert.ok(!/subs\.profiles\.map/.test(card), 'no other device\'s copy in the select')
  // switching away from the copy: confirm first, then change(id, true)
  const sel = card.slice(card.indexOf('async function onSelect'), card.indexOf('async function onRecopy'))
  assert.ok(sel.indexOf('confirm(') >= 0 && sel.indexOf('confirm(') < sel.indexOf("emit('change', id, true)"))
  // recopy / revert are confirmed and disabled once the source is gone
  for (const fn of ['onRecopy', 'onRevert']) {
    const body = card.slice(card.indexOf(`async function ${fn}`))
    assert.ok(body.indexOf('confirm(') < body.indexOf('emit('), fn)
  }
  assert.match(card, /:disabled="working \|\| sourceGone"/)
})

test('device page: dropPrivateProfile only with the confirmed change, actions go to the API', () => {
  const page = src('views/DeviceDetailView.vue')
  assert.match(page, /drop \? \{ dropPrivateProfile: true \} : \{\}/)
  assert.ok(page.includes('devicesApi.copyProfile') && page.includes('devicesApi.recopyProfile') && page.includes('devicesApi.revertProfile'))
  assert.ok(page.includes("'private_profile_drop'"), 'a stale page reloads on the 409')
  assert.ok(page.includes('subs.dropProfile(res.deletedProfileId)'))
  assert.ok(page.includes('也会一起删除'), 'deleting the device says its copy goes too')
  const api = src('api/devices.ts')
  for (const p of ['rule-profile/copy', 'rule-profile/recopy', 'rule-profile/revert'])
    assert.ok(api.includes(p), p)
})

test('choosers offer shared profiles only', () => {
  const form = src('components/subscriptions/SubscriberEditForm.vue')
  assert.ok(form.includes('store.sharedProfiles.map'))
  assert.ok(!/store\.profiles\b/.test(form), 'no private copy as a subscriber default')
  const flow = src('components/topology/RuleFlowView.vue')
  assert.ok(flow.includes('subs.sharedProfiles.map'))
  assert.ok(!/subs\.profiles\[0\]/.test(flow))
  const store = src('stores/subscriptions.ts')
  assert.match(store, /sharedProfiles = computed\(\(\) => profiles\.value\.filter\(p => p\.ownerDeviceId == null\)\)/)
})

test('profile editor: banner, subscription-only settings hidden, picker on private copies', () => {
  const v = src('views/RuleProfileView.vue')
  assert.ok(v.includes('privateBanner('), 'banner')
  assert.match(v, /<a-form-item v-if="!priv" class="mb-0!">\s*<label class="sy-row cursor-pointer">\s*<a-switch v-model:checked="inheritGlobal"/)
  assert.match(v, /<a-form-item v-if="!priv" class="mb-0! mt-3">\s*<label class="sy-row cursor-pointer">\s*<a-switch v-model:checked="geoipNoResolve"/)
  assert.match(v, /<div v-if="!priv" class="sy-rp-final">/, '兜底 row hidden')
  assert.ok(v.includes('兜底出口、接上全局规则、防 DNS 泄露只影响订阅'))
  assert.ok(v.includes(':picks="priv ? picks : undefined"'))
  assert.ok(v.includes('ruleProfilesApi.picks('))
  assert.match(v, /inheritGlobal\.value && !priv\.value \? globalSplit\.value\.pre\.length : 0/, 'a copy has no 前置 offset')
  const list = src('components/subscriptions/profile/ProfileGroupList.vue')
  assert.match(list, /v-if="forDevice && g\.kind === 'select'"/)
  assert.ok(v.includes(':for-device="priv"') && v.includes('@retry-picks='), 'pickers on a copy, with a retry')
  const pick0 = src('components/subscriptions/profile/DevicePickSelect.vue')
  assert.ok(pick0.includes('pickState(') && pick0.includes('state.stopped'), 'the picker mirrors the second attempt')
  assert.ok(pick0.includes('没读到这台设备现在用哪个') && pick0.includes("emit('retry')"), 'a failed load is not 「保存后可以在这里选」')
  // review r19: other layers keep the server's labels and lead to the device
  assert.ok(v.includes('onlyProfile: priv.value'))
  assert.match(v, /if \(priv\.value && r\.layer !== 'profile'\)/)
  // review r19: a reused id is another profile; the copy's editor names its owner
  assert.ok(v.includes('profileReplaced(b, now)') && v.includes('ownerDeviceId: owner'))
  assert.ok(list.includes('pickFirst(g, member)'))
  const pick = src('components/subscriptions/profile/DevicePickSelect.vue')
  assert.ok(pick.includes('这台设备用'))
})

test('profiles panel: shared grid, a separate 设备专用 section without 删除', () => {
  const p = src('components/subscriptions/RuleProfilesPanel.vue')
  assert.ok(p.includes('v-for="p in sharedProfiles"'))
  assert.ok(p.includes('设备专用（${privateProfiles.length}）'))
  const own = p.slice(p.indexOf('v-for="p in privateProfiles"'), p.indexOf('</SectionCard>', p.indexOf('v-for="p in privateProfiles"')))
  assert.ok(own.includes('去设备') && !own.includes('删除'))
  assert.ok(p.includes('不能再「重新复制」'))
})

test('device list / page: a private copy follows renames and deletes in the store', () => {
  const dv = src('views/DevicesView.vue')
  const toggle = dv.slice(dv.indexOf('async function toggle('), dv.indexOf('async function remove('))
  assert.ok(toggle.indexOf('devicesApi.get(d.id)') < toggle.indexOf('devicesApi.update('), 'toggle starts from the saved device')
  assert.match(dv, /x\.ownerDeviceId === d\.id[\s\S]*subs\.dropProfile/)
  const use = src('composables/useDevice.ts')
  assert.match(use, /x\.ownerDeviceId === did[\s\S]*subs\.dropProfile/)
  const dd = src('views/DeviceDetailView.vue')
  const rename = dd.slice(dd.indexOf('async function rename('), dd.indexOf('async function removeDevice('))
  assert.ok(rename.includes('subs.loadProfiles()'))
})
