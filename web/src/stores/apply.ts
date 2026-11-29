import type { ApplyResult } from '@/api/types'
import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { statusApi } from '@/api'
import { feedback } from '@/utils/feedback'
import { gatewayApplyWarning } from '@/utils/gateway'

const STATUS_TEXT: Record<ApplyResult['status'], string> = {
  applied: '已应用',
  check_failed: '配置检查失败',
  start_failed: 'sing-box 启动失败',
  skipped: '未运行',
  invalid: '配置无效',
}

export function applyStatusText(s: ApplyResult['status']): string {
  return STATUS_TEXT[s] ?? s
}

/** Tracks the outcome of the last config apply and drives the top banner. */
export const useApplyStore = defineStore('apply', () => {
  const last = ref<ApplyResult | null>(null)
  const reapplying = ref(false)
  const dismissed = ref(false)

  const banner = computed<null | { type: 'warning' | 'error', title: string, detail: string, gateway?: boolean }>(() => {
    const a = last.value
    if (!a || dismissed.value)
      return null
    if (a.status === 'skipped')
      return { type: 'warning', title: '未找到 sing-box，配置已保存但未运行', detail: a.error }
    if (!a.ok)
      return { type: 'error', title: `应用失败：${applyStatusText(a.status)}`, detail: a.error }
    // v0.5: config applied, but 旁路由 was requested and could not be enabled
    const gw = gatewayApplyWarning(a)
    if (gw)
      return { type: 'warning', title: gw.title, detail: gw.detail, gateway: true }
    return null
  })

  /** toast: false when the caller already told the user it worked (or the save was automatic) */
  function report(a: ApplyResult, opts: { toast?: boolean } = {}) {
    last.value = a
    dismissed.value = false
    if (opts.toast !== false && a.ok && a.status !== 'skipped' && !gatewayApplyWarning(a))
      feedback.message.success('已应用', 1.5)
  }

  async function reapply() {
    reapplying.value = true
    try {
      await statusApi.apply()
    }
    finally {
      reapplying.value = false
    }
  }

  function dismiss() {
    dismissed.value = true
  }

  return { last, banner, reapplying, report, reapply, dismiss }
})
