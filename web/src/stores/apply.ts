import type { ApplyResult } from '@/api/types'
import { defineStore } from 'pinia'
import { ref } from 'vue'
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

/** The outcome of the last config apply of this page; useHealth shows it. */
export const useApplyStore = defineStore('apply', () => {
  const last = ref<ApplyResult | null>(null)
  const reapplying = ref(false)

  /** toast: false when the caller already told the user it worked (or the save was automatic) */
  function report(a: ApplyResult, opts: { toast?: boolean } = {}) {
    last.value = a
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

  /** "设置已保存并生效" after a save; only "设置已保存" when it was not applied (the strip at the top says why) */
  function savedText(what: string): string {
    return `${what}已保存${last.value?.ok ? '并生效' : ''}`
  }

  return { last, reapplying, report, reapply, savedText }
})
