// v0.16 rules page: every rules surface uses the shared page editor (no modal / drawer editing),
// the device page has its own 分流规则 tab with entry points, and the live speed is wired.
import assert from 'node:assert/strict'
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs'
import { join } from 'node:path'
import { test } from 'node:test'
import { fileURLToPath } from 'node:url'

const src = (f: string) => readFileSync(new URL(`../src/${f}`, import.meta.url), 'utf8')
const root = fileURLToPath(new URL('../src', import.meta.url))
function walk(dir: string, out: string[] = []): string[] {
  for (const name of readdirSync(dir)) {
    const p = join(dir, name)
    if (statSync(p).isDirectory())
      walk(p, out)
    else if (/\.(?:vue|ts)$/.test(p))
      out.push(p)
  }
  return out
}

test('device page: 分流规则 tab with the shared workbench', () => {
  const dd = src('views/DeviceDetailView.vue')
  assert.match(dd, /key: 'rules'/)
  assert.match(dd, /<RulesWorkbench[\s\S]*?scope="device"/)
  assert.match(dd, /v-model:view="viewQuery"/)
  // old #rules links land on the new tab
  assert.match(dd, /hash === '#rules' \? 'rules' : 'connect'/)
  // kept mounted across tab switches so unsaved edits survive
  assert.match(dd, /v-if="rulesMounted" v-show="tab === 'rules'"/)
  // 规则体检 jumps flash the row instead of querying the DOM
  assert.match(dd, /rulesEditor\.value\?\.flashRule\(/)
  assert.doesNotMatch(dd, /querySelectorAll\('#rules \.sy-rule'\)/)
})

test('node and global rules use the workbench too', () => {
  assert.match(src('views/NodeRulesView.vue'), /<RulesWorkbench[\s\S]*?scope="node"/)
  const gr = src('views/GlobalRulesView.vue')
  assert.match(gr, /<RulesWorkbench[\s\S]*?scope="global"[\s\S]*?stages/)
  assert.doesNotMatch(gr, /preEditor|moveToPre|moveToPost|saveBoth/)
})

test('no modal / drawer rule editing remains', () => {
  for (const f of ['components/device/RuleEditor.vue', 'components/device/RuleEditModal.vue', 'components/device/RuleRow.vue', 'components/device/RuleJsonEditor.vue', 'components/device/SmartRuleInput.vue', 'components/device/QuickPacks.vue', 'components/nodes/NodeRulesDrawer.vue'])
    assert.equal(existsSync(join(root, f)), false, `${f} should be deleted`)
  const offenders = walk(root).filter(f => /^import .*(?:RuleEditModal|device\/RuleEditor|device\/RuleRow|RuleJsonEditor|device\/SmartRuleInput|device\/QuickPacks|NodeRulesDrawer)/m.test(readFileSync(f, 'utf8')))
  assert.deepEqual(offenders, [])
})

test('routes and entry points', () => {
  const r = src('router/index.ts')
  assert.match(r, /name: 'node-rules'/)
  assert.match(r, /nodes\/:id\(\\\\d\+\)\/rules/)
  assert.match(src('views/NodesView.vue'), /name: 'node-rules'/)
  assert.match(src('components/devices/DeviceCard.vue'), /tab: 'rules'/)
})

test('device page polls fast for the live speed; lists show it', () => {
  assert.match(src('views/DeviceDetailView.vue'), /useDeviceActivity\(2_000, \{ fast: true \}\)/)
  // v0.16: pushed over /api/live; the live store polls the endpoint only as the HTTP fallback
  assert.match(src('composables/useDeviceActivity.ts'), /useLiveTopic<ActivityResponse>\('devices'/)
  assert.match(src('stores/live.ts'), /devicesApi\.activity\(fast \? \{ fast: true \} : undefined\)/)
  assert.match(src('api/devices.ts'), /\/devices\/activity\?fast=1/)
  assert.match(src('components/device/DeviceHeader.vue'), /<SpeedSparkline/)
  assert.match(src('components/devices/DeviceCard.vue'), /speedPair\(/)
  assert.match(src('components/overview/DeviceRow.vue'), /speedPair\(/)
})
