import type { RouteLocationRaw } from 'vue-router'
import type { Device, DiscoveredClient } from '@/api/types'
import { defineStore } from 'pinia'
import { reactive, ref, shallowRef } from 'vue'

export type AddDeviceMode = 'proxy' | 'gateway'
/**
 * 添加节点 opens on: 'choose' = what to add (v0.31: with 我的服务器 a protocol or a relay route
 * of a server; without servers it is 'paste'), 'server' / 'relay' those two, 'paste' / 'manual'
 * 导入别人的节点.
 */
export type AddNodeTab = 'choose' | 'paste' | 'manual' | 'server' | 'relay'

/** App-wide UI state: the globally mounted 添加设备 / 添加节点 dialogs and the offline flag. */
export const useUiStore = defineStore('ui', () => {
  const addDevice = reactive<{ open: boolean, client: DiscoveredClient | null, mode?: AddDeviceMode }>({
    open: false,
    client: null,
    mode: undefined,
  })
  const addNode = reactive<{ open: boolean, tab: AddNodeTab }>({ open: false, tab: 'paste' })
  /** /api/auth/state could not be reached */
  const offline = ref(false)
  /** last device created by the global AddDeviceWizard (pages watch this instead of @created) */
  const lastCreatedDevice = shallowRef<Device | null>(null)
  /** bumped after the global AddNodeDialog imported nodes: { count, at } */
  const lastImport = shallowRef<{ count: number, at: number } | null>(null)
  /** set by PageHeader: shown in MobileTopBar (falls back to route meta.title) */
  const pageTitle = ref<string | null>(null)
  /** set by PageHeader `back`: MobileTopBar shows a back arrow */
  const pageBack = shallowRef<RouteLocationRaw | null>(null)

  function openAddDevice(opts: { client?: DiscoveredClient | null, mode?: AddDeviceMode } = {}) {
    addDevice.client = opts.client ?? null
    addDevice.mode = opts.mode
    addDevice.open = true
  }

  function closeAddDevice() {
    addDevice.open = false
  }

  function openAddNode(tab: AddNodeTab = 'paste') {
    addNode.tab = tab
    addNode.open = true
  }

  function closeAddNode() {
    addNode.open = false
  }

  function deviceCreated(d: Device) {
    lastCreatedDevice.value = d
  }

  function nodesImported(count: number) {
    lastImport.value = { count, at: Date.now() }
  }

  function setOffline(v: boolean) {
    offline.value = v
  }

  /**
   * 一键升级 in progress: Switchyard restarts and every session ends. While set, the
   * offline screen, the /login redirect on 401 and global error toasts stay away
   * (the upgrade dialog shows 「正在重启…」 and handles the restart itself).
   */
  const upgrading = ref(false)
  function setUpgrading(v: boolean) {
    upgrading.value = v
  }

  return { addDevice, addNode, offline, upgrading, pageTitle, pageBack, lastCreatedDevice, lastImport, deviceCreated, nodesImported, openAddDevice, closeAddDevice, openAddNode, closeAddNode, setOffline, setUpgrading }
})
