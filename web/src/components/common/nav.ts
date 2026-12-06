import type { Component } from 'vue'
import { ApartmentOutlined, ApiOutlined, BarChartOutlined, BranchesOutlined, CloudServerOutlined, GlobalOutlined, HomeOutlined, InboxOutlined, LaptopOutlined, NodeIndexOutlined, SettingOutlined, ShareAltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useAlertsStore } from '@/stores/alerts'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { isDead } from '@/utils/outbound'

export type NavGroup = 'main' | 'advanced' | 'bottom'

/**
 * v0.16 sidebar sections (desktop): 首页 · 接入 · 线路 · 运营 · 高级 · 系统设置.
 * `home` and `system` have no heading; the rail shows a divider between sections.
 */
export type NavSection = 'home' | 'access' | 'lines' | 'ops' | 'advanced' | 'system'

export const NAV_SECTIONS: readonly { key: NavSection, label?: string }[] = [
  { key: 'home' },
  { key: 'access', label: '接入' },
  { key: 'lines', label: '线路' },
  { key: 'ops', label: '运营' },
  { key: 'advanced', label: '高级' },
  { key: 'system' },
]

export interface NavItem {
  name: string
  label: string
  /** shorter label for the phone tab bar (defaults to label) */
  short?: string
  icon: Component
  group: NavGroup
  /** sidebar section (desktop) */
  section: NavSection
  /** numeric badge (never part of the label) */
  count?: number
  /** v0.10: 'warn' = the count needs attention (未处理提醒) */
  countTone?: 'warn'
  /** false = not a phone tab (listed in the 更多 sheet instead); default true for main items */
  tab?: boolean
  /** red dot (e.g. every enabled node timed out) */
  alert?: boolean
  /** status dot: ok = 已生效, warn = 未生效 */
  dot?: 'ok' | 'warn'
  dotLabel?: string
}

/** accessible name of a nav link: label plus whatever the badge / dot says (rail shows no text) */
export function navAriaLabel(i: NavItem): string {
  const parts = [i.label]
  if (i.alert)
    parts.push('所有节点都连不上')
  else if (i.dotLabel)
    parts.push(i.dotLabel)
  if (i.count)
    parts.push(i.countTone === 'warn' ? `${i.count} 条待处理` : `${i.count} 个`)
  return parts.join('，')
}

/** true when an item hidden behind 更多 needs attention (warn count or red dot) */
export function needsAttention(i: NavItem): boolean {
  return !!i.alert || (i.countTone === 'warn' && !!i.count) || i.dot === 'warn'
}

/** Navigation model shared by the sidebar, the mobile tab bar and the 更多 sheet. */
export function useNav() {
  const route = useRoute()
  const statusStore = useStatusStore()
  const nodesStore = useNodesStore()
  const devicesStore = useDevicesStore()
  const gateway = useGatewayStore()
  const alerts = useAlertsStore()

  const counts = computed(() => statusStore.status?.counts)

  const allNodesDead = computed(() => {
    const enabled = nodesStore.nodes.filter(n => n.enabled)
    return enabled.length > 0 && enabled.every(isDead)
  })

  /** 旁路由 is hidden when the host can't do it (not Linux) and no device uses it */
  const showGateway = computed(() => !gateway.unsupportedOs || devicesStore.devices.some(d => d.access === 'gateway'))

  const gatewayDot = computed<NavItem['dot']>(() => {
    const g = statusStore.status?.gateway
    if (!g?.enabled)
      return undefined
    return g.active ? 'ok' : 'warn'
  })

  const gatewayOn = computed(() => !!statusStore.status?.gateway?.enabled)

  const items = computed<NavItem[]>(() => {
    const list: NavItem[] = [
      { name: 'overview', label: '首页', icon: HomeOutlined, group: 'main', section: 'home' },
      { name: 'devices', label: '设备', icon: LaptopOutlined, group: 'main', section: 'access', count: counts.value?.devices },
    ]
    if (showGateway.value) {
      list.push({
        name: 'gateway',
        label: '旁路由',
        icon: ApartmentOutlined,
        group: 'main',
        section: 'access',
        // v0.16: a phone tab only while it is switched on (otherwise it lives in 更多)
        tab: gatewayOn.value,
        dot: gatewayDot.value,
        dotLabel: gatewayDot.value === 'ok' ? '已生效' : gatewayDot.value === 'warn' ? '未生效' : undefined,
      })
    }
    list.push(
      { name: 'nodes', label: '节点', icon: GlobalOutlined, group: 'main', section: 'lines', count: counts.value?.nodes, alert: allNodesDead.value },
      { name: 'servers', label: '我的服务器', short: '服务器', icon: CloudServerOutlined, group: 'main', section: 'lines', count: counts.value?.relays || undefined },
      // 订阅 / 流量与用量 / 连接 sit in the main group on desktop; on phones they live in 更多
      { name: 'subscriptions', label: '订阅', icon: ShareAltOutlined, group: 'main', section: 'ops', tab: false },
      { name: 'usage', label: '流量与用量', short: '流量', icon: BarChartOutlined, group: 'main', section: 'ops', tab: false, count: alerts.count || undefined, countTone: 'warn' },
      // v0.32 连接: who is using the network right now (Clash Verge's Connections + Logs)
      { name: 'connections', label: '连接', icon: ApiOutlined, group: 'main', section: 'ops', tab: false },
      { name: 'rules', label: '分流规则', icon: BranchesOutlined, group: 'advanced', section: 'advanced' },
      { name: 'requests', label: '待处理请求', icon: InboxOutlined, group: 'advanced', section: 'advanced' },
      { name: 'topology', label: '配置拓扑', icon: NodeIndexOutlined, group: 'advanced', section: 'advanced' },
      { name: 'system', label: '系统设置', icon: SettingOutlined, group: 'bottom', section: 'system' },
    )
    return list
  })

  /** phone tab bar items (首页 · 设备 · [旁路由] · 节点 · 服务器) and the rest (更多 sheet) */
  const tabs = computed(() => items.value.filter(i => i.group === 'main' && i.tab !== false))
  const more = computed(() => items.value.filter(i => i.group !== 'main' || i.tab === false))
  /** the 更多 tab gets a warn dot when something inside it needs attention */
  const moreAttention = computed(() => more.value.some(needsAttention))

  /** nav key of the current route (device detail → devices, node rules → nodes) */
  const active = computed(() => {
    const n = String(route.name ?? '')
    // v0.18: server detail page → 我的服务器
    if (n === 'server')
      return 'servers'
    if (n === 'rule-profile' || n === 'rule-profile-new')
      return 'rules'
    return n === 'device' ? 'devices' : n === 'node-rules' ? 'nodes' : n
  })

  return { items, active, showGateway, tabs, more, moreAttention }
}
