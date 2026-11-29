import type { Component } from 'vue'
import type { RouteRecordRaw } from 'vue-router'
import { ApartmentOutlined, BranchesOutlined, CloudServerOutlined, GlobalOutlined, HomeOutlined, LaptopOutlined, NodeIndexOutlined, SettingOutlined } from '@antdv-next/icons'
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
    order?: number
    icon?: Component
    /** add <meta name=referrer content=no-referrer> while on this page (setup token in the URL) */
    noReferrer?: boolean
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
      { path: 'nodes', name: 'nodes', component: () => import('@/views/NodesView.vue'), meta: { title: '节点', nav: 'main', order: 3, icon: GlobalOutlined } },
      { path: 'gateway', name: 'gateway', component: () => import('@/views/GatewayView.vue'), meta: { title: '旁路由', nav: 'main', order: 4, icon: ApartmentOutlined } },
      { path: 'rules', name: 'rules', component: () => import('@/views/GlobalRulesView.vue'), meta: { title: '分流规则', nav: 'advanced', order: 5, icon: BranchesOutlined } },
      { path: 'topology', name: 'topology', component: () => import('@/views/TopologyView.vue'), meta: { title: '线路图', nav: 'advanced', order: 6, icon: NodeIndexOutlined } },
      { path: 'relays', name: 'relays', component: () => import('@/views/RelaysView.vue'), meta: { title: '中转机', nav: 'advanced', order: 7, icon: CloudServerOutlined } },
      { path: 'system', name: 'system', component: () => import('@/views/SystemView.vue'), meta: { title: '系统设置', nav: 'bottom', order: 8, icon: SettingOutlined } },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
  scrollBehavior: (_to, _from, saved) => saved ?? { top: 0 },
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
