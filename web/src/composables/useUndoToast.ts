import { useApplyStore } from '@/stores/apply'
import { feedback, undoToast } from '@/utils/feedback'

/**
 * Instant-apply with undo: apply('已切换为 全部走代理', doFn, undoFn) runs doFn, then shows
 * 「{label} · 已生效  撤销」 for 6 s (已保存 when it was not applied: the strip at the top says why). Errors from doFn are rethrown (no toast); undo errors toast.
 */
export function useUndoToast() {
  async function apply(label: string, doFn: () => Promise<unknown> | unknown, undoFn: () => Promise<unknown> | unknown): Promise<void> {
    await doFn()
    undoToast(`${label} · ${useApplyStore().last?.ok === false ? '已保存' : '已生效'}`, async () => {
      try {
        await undoFn()
        feedback.message.info('已撤销')
      }
      catch {
        // the http client already showed the error
      }
    })
  }
  return { apply }
}
