<script setup lang="ts">
import type { MenuItemType } from 'antdv-next'
import { ApartmentOutlined, BranchesOutlined, DashboardOutlined, DesktopOutlined, GlobalOutlined, LogoutOutlined, NodeIndexOutlined, SettingOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useStatusStore } from '@/stores/status'
import BrandLogo from './BrandLogo.vue'
import ThemeToggle from './ThemeToggle.vue'

defineProps<{ collapsed: boolean }>()
const emit = defineEmits<{ logout: [] }>()

const route = useRoute()
const router = useRouter()
const statusStore = useStatusStore()

const counts = computed(() => statusStore.status?.counts)
const gatewayLabel = computed(() => {
  const g = statusStore.status?.gateway
  if (!g?.enabled)
    return '旁路由'
  return g.active ? '旁路由 · 开' : '旁路由 · 未生效'
})

const items = computed<MenuItemType[]>(() => [
  { key: 'overview', label: '总览', icon: DashboardOutlined },
  { key: 'topology', label: '拓扑', icon: NodeIndexOutlined },
  { key: 'devices', label: counts.value ? `设备 · ${counts.value.devices}` : '设备', icon: DesktopOutlined },
  { key: 'nodes', label: counts.value ? `节点 · ${counts.value.nodes}` : '节点', icon: GlobalOutlined },
  { key: 'gateway', label: gatewayLabel.value, icon: ApartmentOutlined },
  { key: 'rules', label: '全局规则', icon: BranchesOutlined },
  { key: 'system', label: '系统', icon: SettingOutlined },
])

const selected = computed(() => {
  const name = String(route.name ?? '')
  return [name === 'device' ? 'devices' : name]
})

const sb = computed(() => statusStore.status?.singbox)
const sbText = computed(() => {
  if (!sb.value)
    return { cls: 'lat-none', text: '状态未知' }
  if (!sb.value.available)
    return { cls: 'lat-fair', text: '未找到 sing-box' }
  return sb.value.running ? { cls: 'lat-good', text: '运行中' } : { cls: 'lat-bad', text: '未运行' }
})
const appVersion = computed(() => statusStore.status?.version ?? '')
const sbVersion = computed(() => sb.value?.version.replace(/^sing-box version\s*/, '') ?? '')

function go(info: { key: string | number }) {
  void router.push({ name: String(info.key) })
}
</script>

<template>
  <div class="flex flex-col h-full">
    <div class="px-5 h-14 flex items-center">
      <BrandLogo :show-text="!collapsed" />
    </div>
    <a-menu
      mode="inline"
      :selected-keys="selected"
      :items="items"
      :inline-collapsed="collapsed"
      class="flex-1 border-none! bg-transparent!"
      @click="go"
    />
    <div class="px-3 pt-2 flex items-center gap-1" :class="collapsed ? 'flex-col' : ''">
      <ThemeToggle />
      <a-tooltip title="退出登录">
        <a-button type="text" aria-label="退出登录" @click="emit('logout')">
          <template #icon>
            <LogoutOutlined />
          </template>
        </a-button>
      </a-tooltip>
    </div>
    <div v-if="!collapsed" class="px-5 py-4 text-[12px] leading-5">
      <div :class="sbText.cls" class="font-500">
        ● {{ sbText.text }}
        <span v-if="sbVersion" class="color-ant-text-tertiary font-400">sing-box {{ sbVersion }}</span>
      </div>
      <div v-if="statusStore.status?.lastVersion" class="color-ant-text-tertiary">
        配置版本 #{{ statusStore.status.lastVersion.id }}
      </div>
      <div v-if="appVersion" class="color-ant-text-tertiary mono text-[11.5px]!" :title="`Switchyard ${appVersion}`">
        Switchyard {{ appVersion }}
      </div>
    </div>
  </div>
</template>
