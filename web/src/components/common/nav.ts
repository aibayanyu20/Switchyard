import type { Component } from 'vue'
import { ApartmentOutlined, BranchesOutlined, CloudServerOutlined, GlobalOutlined, HomeOutlined, LaptopOutlined, NodeIndexOutlined, SettingOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRoute } from 'vue-router'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { isDead } from '@/utils/outbound'

export type NavGroup = 'main' | 'advanced' | 'bottom'

export interface NavItem {
  name: string
  label: string
  icon: Component
  group: NavGroup
  /** numeric badge (never part of the label) */
  count?: number
  /** red dot (e.g. every enabled node timed out) */
  alert?: boolean
  /** status dot: ok = 已生效, warn = 未生效 */
  dot?: 'ok' | 'warn'
  dotLabel?: string
}

/** Navigation model shared by the sidebar, the mobile tab bar and the 更多 sheet. */
export function useNav() {
  const route = useRoute()
  const statusStore = useStatusStore()
  const nodesStore = useNodesStore()
  const devicesStore = useDevicesStore()
  const gateway = useGatewayStore()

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

  const items = computed<NavItem[]>(() => {
    const list: NavItem[] = [
      { name: 'overview', label: '首页', icon: HomeOutlined, group: 'main' },
      { name: 'devices', label: '设备', icon: LaptopOutlined, group: 'main', count: counts.value?.devices },
      { name: 'nodes', label: '节点', icon: GlobalOutlined, group: 'main', count: counts.value?.nodes, alert: allNodesDead.value },
    ]
    if (showGateway.value) {
      list.push({
        name: 'gateway',
        label: '旁路由',
        icon: ApartmentOutlined,
        group: 'main',
        dot: gatewayDot.value,
        dotLabel: gatewayDot.value === 'ok' ? '已生效' : gatewayDot.value === 'warn' ? '未生效' : undefined,
      })
    }
    list.push(
      { name: 'rules', label: '分流规则', icon: BranchesOutlined, group: 'advanced' },
      { name: 'topology', label: '线路图', icon: NodeIndexOutlined, group: 'advanced' },
      { name: 'relays', label: '中转机', icon: CloudServerOutlined, group: 'advanced', count: counts.value?.relays || undefined },
      { name: 'system', label: '系统设置', icon: SettingOutlined, group: 'bottom' },
    )
    return list
  })

  /** nav key of the current route (device detail → devices) */
  const active = computed(() => {
    const n = String(route.name ?? '')
    return n === 'device' ? 'devices' : n
  })

  return { items, active, showGateway }
}
