import type { Ref } from 'vue'
import { onBeforeUnmount, onMounted } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import { confirm } from '@/utils/feedback'

export interface LeaveGuardOptions {
  title?: string
  content?: string
  /** also guard in-app route changes (default true) */
  route?: boolean
}

/**
 * Asks 「有修改还没保存」 before leaving the route or closing the tab while `dirty`.
 * confirmDiscard() is the same dialog for closing a modal / drawer. Replaces window.confirm.
 */
export function useLeaveGuard(dirty: Ref<boolean>, opts: LeaveGuardOptions = {}) {
  function confirmDiscard(): Promise<boolean> {
    if (!dirty.value)
      return Promise.resolve(true)
    return confirm({
      title: opts.title ?? '有修改还没保存',
      content: opts.content ?? '离开后这些修改会丢失。',
      okText: '不保存，离开',
      cancelText: '继续编辑',
      danger: true,
    })
  }

  if (opts.route !== false)
    onBeforeRouteLeave(() => confirmDiscard())

  const onUnload = (e: BeforeUnloadEvent) => {
    if (dirty.value) {
      e.preventDefault()
      e.returnValue = ''
    }
  }
  onMounted(() => window.addEventListener('beforeunload', onUnload))
  onBeforeUnmount(() => window.removeEventListener('beforeunload', onUnload))

  return { confirmDiscard }
}
