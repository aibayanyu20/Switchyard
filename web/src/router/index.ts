import type { RouteRecordRaw } from 'vue-router'
import { createRouter, createWebHistory } from 'vue-router'
import { useAuthStore } from '@/stores/auth'

declare module 'vue-router' {
  interface RouteMeta {
    title?: string
    /** public pages render without the app shell */
    public?: boolean
  }
}

const routes: RouteRecordRaw[] = [
  { path: '/setup', name: 'setup', component: () => import('@/views/SetupView.vue'), meta: { title: '初始化', public: true } },
  { path: '/login', name: 'login', component: () => import('@/views/LoginView.vue'), meta: { title: '登录', public: true } },
  {
    path: '/',
    component: () => import('@/layouts/AppLayout.vue'),
    children: [
      { path: '', name: 'overview', component: () => import('@/views/OverviewView.vue'), meta: { title: '总览' } },
      { path: 'topology', name: 'topology', component: () => import('@/views/TopologyView.vue'), meta: { title: '路由拓扑' } },
      { path: 'devices', name: 'devices', component: () => import('@/views/DevicesView.vue'), meta: { title: '设备' } },
      { path: 'devices/:id(\\d+)', name: 'device', component: () => import('@/views/DeviceDetailView.vue'), meta: { title: '设备详情' }, props: r => ({ id: Number(r.params.id) }) },
      { path: 'nodes', name: 'nodes', component: () => import('@/views/NodesView.vue'), meta: { title: '节点' } },
      { path: 'gateway', name: 'gateway', component: () => import('@/views/GatewayView.vue'), meta: { title: '旁路由' } },
      { path: 'rules', name: 'rules', component: () => import('@/views/GlobalRulesView.vue'), meta: { title: '全局规则' } },
      { path: 'system', name: 'system', component: () => import('@/views/SystemView.vue'), meta: { title: '系统' } },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

export const router = createRouter({
  history: createWebHistory(),
  routes,
})

router.beforeEach(async (to) => {
  const auth = useAuthStore()
  let st
  try {
    st = await auth.ensure()
  }
  catch {
    // server unreachable: let the page render; requests will surface the error
    return true
  }
  if (!st.setup)
    return to.name === 'setup' ? true : { name: 'setup' }
  if (to.name === 'setup')
    return st.loggedIn ? { name: 'overview' } : { name: 'login' }
  if (!st.loggedIn) {
    if (to.name === 'login')
      return true
    return { name: 'login', query: to.fullPath !== '/' ? { redirect: to.fullPath } : {} }
  }
  if (to.name === 'login')
    return { name: 'overview' }
  return true
})

router.afterEach((to) => {
  document.title = to.meta.title ? `${to.meta.title} · Switchyard` : 'Switchyard'
})
