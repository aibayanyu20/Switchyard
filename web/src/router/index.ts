import type { Component } from 'vue'
import type { RouteRecordRaw } from 'vue-router'
import { ApartmentOutlined, ApiOutlined, BarChartOutlined, BranchesOutlined, CloudServerOutlined, GlobalOutlined, HomeOutlined, InboxOutlined, LaptopOutlined, NodeIndexOutlined, SettingOutlined, ShareAltOutlined } from '@antdv-next/icons'
import { createRouter, createWebHistory } from 'vue-router'
import ConnectionLost from '@/components/ui/ConnectionLost.vue'
import { useAuthStore } from '@/stores/auth'
import { useUiStore } from '@/stores/ui'
import { authRedirect } from '@/utils/authFlow'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    /** public pages render without the app shell */
    public?: boolean
    /** navigation placement (the nav itself lives in components/common/nav.ts) */
    nav?: 'main' | 'advanced' | 'bottom'
    /** sidebar order (unique; mirrors components/common/nav.ts) */
    order?: number
    icon?: Component
    /** add <meta name=referrer content=no-referrer> while on this page (setup token in the URL) */
    noReferrer?: boolean
    /** v0.31 dashboard pages: the content column is 1680px wide instead of 1200px */
    wide?: boolean
  }
}

const routes: RouteRecordRaw[] = [
  { path: '/setup', name: 'setup', component: () => import('@/views/SetupView.vue'), meta: { title: '创建账号', public: true, noReferrer: true } },
  { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue'), meta: { title: '登录', public: true } },
  { path: '/offline', name: 'offline', component: ConnectionLost, meta: { public: true, title: '连不上服务' } },
  {
    path: '/',
    component: () => import('@/layouts/AppLayout.vue'),
    children: [
      { path: '', name: 'overview', component: () => import('@/views/OverviewView.vue'), meta: { title: '首页', nav: 'main', order: 1, icon: HomeOutlined } },
      { path: 'devices', name: 'devices', component: () => import('@/views/DevicesView.vue'), meta: { title: '设备', nav: 'main', order: 2, icon: LaptopOutlined } },
      { path: 'devices/:id(\\d+)', name: 'device', component: () => import('@/views/DeviceDetailView.vue'), meta: { title: '设备详情' }, props: r => ({ id: Number(r.params.id) }) },
      // v0.16: node rules are a page (was a drawer); /nodes?rules=<id> redirects here
      { path: 'nodes/:id(\\d+)/rules', name: 'node-rules', component: () => import('@/views/NodeRulesView.vue'), meta: { title: '节点规则' }, props: r => ({ id: Number(r.params.id) }) },
      { path: 'nodes', name: 'nodes', component: () => import('@/views/NodesView.vue'), meta: { title: '节点', nav: 'main', order: 4, icon: GlobalOutlined } },
      { path: 'servers', name: 'servers', component: () => import('@/views/ServersView.vue'), meta: { title: '我的服务器', nav: 'main', order: 5, icon: CloudServerOutlined, wide: true } },
      { path: 'gateway', name: 'gateway', component: () => import('@/views/GatewayView.vue'), meta: { title: '旁路由', nav: 'main', order: 3, icon: ApartmentOutlined } },
      // v0.18: rule profiles and server details are pages (were dialogs / a drawer with more dialogs on top)
      // v0.20: they moved from 订阅 to 分流规则 (devices use them too); the old links redirect
      { path: 'subscriptions/profiles/new', redirect: { name: 'rule-profile-new' } },
      { path: 'subscriptions/profiles/:id(\\d+)', redirect: to => ({ name: 'rule-profile', params: to.params, query: to.query }) },
      { path: 'rules/profiles/new', name: 'rule-profile-new', component: () => import('@/views/RuleProfileView.vue'), meta: { title: '新建规则方案' } },
      { path: 'rules/profiles/:id(\\d+)', name: 'rule-profile', component: () => import('@/views/RuleProfileView.vue'), meta: { title: '规则方案' }, props: r => ({ id: Number(r.params.id) }) },
      { path: 'servers/:id(\\d+)', name: 'server', component: () => import('@/views/ServerDetailView.vue'), meta: { title: '服务器详情' }, props: r => ({ id: Number(r.params.id) }) },
      { path: 'subscriptions', name: 'subscriptions', component: () => import('@/views/SubscriptionsView.vue'), beforeEnter: to => to.query.tab === 'profiles' ? { name: 'rules', query: { tab: 'profiles' } } : true, meta: { title: '订阅', nav: 'main', order: 6, icon: ShareAltOutlined } },
      { path: 'usage', name: 'usage', component: () => import('@/views/UsageView.vue'), meta: { title: '流量与用量', nav: 'main', order: 7, icon: BarChartOutlined } },
      // v0.32 连接: live connections, 已结束, 请求日志 (?tab=closed|log)
      { path: 'connections', name: 'connections', component: () => import('@/views/ConnectionsView.vue'), meta: { title: '连接', nav: 'main', order: 8, icon: ApiOutlined, wide: true } },
      { path: 'rules', name: 'rules', component: () => import('@/views/GlobalRulesView.vue'), meta: { title: '分流规则', nav: 'advanced', order: 9, icon: BranchesOutlined } },
      { path: 'requests', name: 'requests', component: () => import('@/views/RequestsView.vue'), meta: { title: '待处理请求', nav: 'advanced', order: 10, icon: InboxOutlined } },
      { path: 'topology', name: 'topology', component: () => import('@/views/TopologyView.vue'), meta: { title: '配置拓扑', nav: 'advanced', order: 11, icon: NodeIndexOutlined } },
      // v0.9: 中转机 became part of 我的服务器 (old links / bookmarks keep working)
      { path: 'relays', name: 'relays', redirect: { name: 'servers' } },
      { path: 'system', name: 'system', component: () => import('@/views/SystemView.vue'), meta: { title: '系统设置', nav: 'bottom', order: 12, icon: SettingOutlined } },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
  // query-only navigations (e.g. 按顺序 / 按分组 switch) keep the scroll position
  scrollBehavior: (to, from, saved) => saved ?? (to.path === from.path ? false : { top: 0 }),
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  const ui = useUiStore()
  if (to.name === 'offline')
    return true
  let st
  try {
    st = await auth.ensure()
    ui.setOffline(false)
  }
  catch {
    // 一键升级 restarts the server: stay put, the upgrade dialog waits for it
    if (ui.upgrading)
      return false
    ui.setOffline(true)
    return { name: 'offline', query: { redirect: to.fullPath } }
  }
  return authRedirect(st, to)
})

let referrerMeta: HTMLMetaElement | null = null

router.afterEach((to, _from, failure) => {
  if (failure)
    return
  document.title = to.meta.title ? `${to.meta.title} · Switchyard` : 'Switchyard'
  if (to.meta.noReferrer && !referrerMeta) {
    referrerMeta = document.createElement('meta')
    referrerMeta.name = 'referrer'
    referrerMeta.content = 'no-referrer'
    document.head.appendChild(referrerMeta)
  }
  else if (!to.meta.noReferrer && referrerMeta) {
    referrerMeta.remove()
    referrerMeta = null
  }
})
