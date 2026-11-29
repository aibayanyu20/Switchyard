import type { HealthActionKey } from '@/utils/health'
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { nodesApi, statusApi } from '@/api'
import { useApplyStore } from '@/stores/apply'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { APPLY_ACTION_ROUTES } from '@/utils/applyErrors'
import { feedback } from '@/utils/feedback'
import { computeHealth } from '@/utils/health'

/**
 * The app-wide health verdict (utils/health.ts over the status / apply / nodes stores) plus a
 * runner for its issue actions. Actions the caller must handle itself ('proxyAll', 'logs')
 * are returned as false from run() so the caller can react.
 */
export function useHealth() {
  const statusStore = useStatusStore()
  const applyStore = useApplyStore()
  const nodesStore = useNodesStore()
  const ui = useUiStore()
  const router = useRouter()
  const busy = ref<HealthActionKey | null>(null)

  const health = computed(() => computeHealth(statusStore.status, applyStore.last, { nodes: nodesStore.nodes }))
  const level = computed(() => health.value.level)
  const issues = computed(() => health.value.issues)

  /** true when handled here; false for caller-specific actions (proxyAll, logs) */
  async function run(key: HealthActionKey): Promise<boolean> {
    const route = APPLY_ACTION_ROUTES[key as keyof typeof APPLY_ACTION_ROUTES]
    if (route) {
      await router.push(route)
      return true
    }
    busy.value = key
    try {
      switch (key) {
        case 'retry':
        case 'restart':
          await statusApi.apply()
          await statusStore.load()
          return true
        case 'retest': {
          const res = await nodesApi.latency()
          nodesStore.applyLatency(res.results ?? [])
          return true
        }
        case 'importNode':
          ui.openAddNode('paste')
          return true
        case 'gateway':
          await router.push({ name: 'gateway' })
          return true
        default:
          return false
      }
    }
    catch {
      return true
    }
    finally {
      busy.value = null
    }
  }

  function toastIfOk() {
    if (health.value.level === 'ok')
      feedback.message.success('一切正常')
  }

  return { health, level, issues, busy, run, toastIfOk }
}
