import type { BatchResponse } from '@/api/types'
import { batchCheckSummary, batchFailures } from './cards'
import { feedback } from './feedback'

/** Summarises a batch response: success toast, plus a notification listing failed items. */
export function notifyBatch(res: BatchResponse, verb: string, nameOf: (id: number) => string | undefined): void {
  const done = res.done?.length ?? 0
  const failed = batchFailures(res, nameOf)
  if (!failed.length) {
    feedback.message.success(`已${verb} ${done} 项`)
    return
  }
  feedback.notification.warning({
    title: `${verb}：成功 ${done} 项，失败 ${failed.length} 项`,
    description: failed.join('\n'),
    duration: 8,
    style: { whiteSpace: 'pre-line' },
  })
}

/** One notification for a batch check: success toast when all passed, else a warning naming each failure. */
export function notifyBatchCheck(res: BatchResponse, nameOf: (id: number) => string | undefined): void {
  const { passed, failed, lines } = batchCheckSummary(res, nameOf)
  if (!failed) {
    feedback.message.success(`检测完成：${passed} 台全部通过`)
    return
  }
  feedback.notification.warning({
    title: `检测完成：${passed} 台通过，${failed} 台未通过`,
    description: lines.join('\n'),
    duration: 8,
    style: { whiteSpace: 'pre-line' },
  })
}
