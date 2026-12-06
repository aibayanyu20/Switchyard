import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'

// v0.16 UX pass: source-level checks for the app shell (nav.ts / router import stores and
// icons, so they can't be loaded under node:test directly).
const src = (p: string) => readFileSync(new URL(`../src/${p}`, import.meta.url), 'utf8')

test('router: shell pages have unique sidebar orders and the 流量与用量 title', () => {
  const router = src('router/index.ts')
  const orders = [...router.matchAll(/order: (\d+)/g)].map(m => Number(m[1]))
  assert.ok(orders.length >= 10)
  assert.equal(new Set(orders).size, orders.length, `duplicate order in ${orders.join(',')}`)
  assert.match(router, /name: 'usage'.*title: '流量与用量'/)
  // route names behind ?tab= deep links stay
  for (const n of ['overview', 'devices', 'nodes', 'servers', 'gateway', 'subscriptions', 'usage', 'connections', 'rules', 'requests', 'topology', 'system'])
    assert.match(router, new RegExp(`name: '${n}'`))
})

test('nav: sections in order, usage renamed, gateway tab only while on', () => {
  const nav = src('components/common/nav.ts')
  const start = nav.indexOf('export const NAV_SECTIONS')
  const keys = [...nav.slice(start, nav.indexOf('\n]', start)).matchAll(/key: '(\w+)'/g)].map(m => m[1])
  assert.deepEqual(keys, ['home', 'access', 'lines', 'ops', 'advanced', 'system'])
  assert.match(nav, /label: '流量与用量'/)
  assert.doesNotMatch(nav, /label: '用量'/)
  assert.match(nav, /tab: gatewayOn\.value/)
  // item order follows the sections: 首页 · 设备 · 旁路由 · 节点 · 我的服务器 · 订阅 · 流量与用量 · 连接 (v0.32) · 分流规则 · 待处理请求 · 配置拓扑 · 系统设置
  const names = [...nav.matchAll(/name: '(\w+)', label/g)].map(m => m[1])
  assert.deepEqual(names, ['overview', 'devices', 'nodes', 'servers', 'subscriptions', 'usage', 'connections', 'rules', 'requests', 'topology', 'system'])
  assert.ok(nav.indexOf('name: \'devices\'') < nav.indexOf('name: \'gateway\'') && nav.indexOf('name: \'gateway\'') < nav.indexOf('name: \'nodes\''))
})

test('shell: live state shown once in the sidebar and the phone top bar; 更多 warns', () => {
  assert.match(src('components/common/AppSidebar.vue'), /<LiveIndicator :compact="rail" \/>/)
  assert.match(src('components/common/MobileTopBar.vue'), /<LiveIndicator compact \/>/)
  const tabbar = src('components/common/MobileTabBar.vue')
  assert.match(tabbar, /moreAttention/)
  // rail links carry the badge in their accessible name
  assert.match(src('components/common/AppSidebar.vue'), /:aria-label="navAriaLabel\(i\)"/)
})

test('load failure is not an empty list', () => {
  for (const store of ['stores/devices.ts', 'stores/nodes.ts']) {
    const s = src(store)
    assert.match(s, /const error = ref<string \| null>\(null\)/, store)
    assert.match(s, /return \{[^}]*\berror\b/, `${store} exports error`)
  }
  const dv = src('views/DevicesView.vue')
  assert.match(dv, /isEmpty = computed\(\(\) => loaded\.value && !error\.value/)
  assert.match(dv, /<LoadError v-if="loadFailed"/)
  assert.match(src('views/ServersView.vue'), /<LoadError v-if="loadFailed"/)
  const le = src('components/ui/LoadError.vue')
  assert.match(le, /title: '加载失败'/)
  assert.match(le, /retry: \[\]/)
})

test('empty pages have one primary action', () => {
  assert.match(src('views/ServersView.vue'), /<template v-if="!empty" #primary>/)
  assert.match(src('views/SubscriptionsView.vue'), /<template v-if="!tabEmpty" #primary>/)
  assert.match(src('views/DevicesView.vue'), /<template v-if="!isEmpty && !loadFailed" #primary>/)
})

test('legacy page-head shortcuts are gone', () => {
  const uno = readFileSync(new URL('../uno.config.ts', import.meta.url), 'utf8')
  assert.doesNotMatch(uno, /'page-(head|title|sub)'/)
  assert.match(uno, /'up', 'down'/)
})
