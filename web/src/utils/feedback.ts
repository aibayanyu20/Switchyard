import type { VNode } from 'vue'
import { App, message as staticMessage, Modal as staticModal, notification as staticNotification } from 'antdv-next'
import { h } from 'vue'

type AppContext = ReturnType<typeof App.useApp>
type MessageApi = AppContext['message']
type NotificationApi = AppContext['notification']
type ModalApi = AppContext['modal']

/**
 * Theme-aware message/notification/modal instances. FeedbackBridge (rendered inside
 * <a-app>) replaces the static fallbacks with the App.useApp() ones so that
 * non-component code (the http client, stores) can show feedback.
 */
const holder = {
  message: staticMessage as unknown as MessageApi,
  notification: staticNotification as unknown as NotificationApi,
  modal: staticModal as unknown as ModalApi,
}

export function setFeedback(ctx: Pick<AppContext, 'message' | 'notification'> & Partial<Pick<AppContext, 'modal'>>): void {
  holder.message = ctx.message
  holder.notification = ctx.notification
  if (ctx.modal)
    holder.modal = ctx.modal
}

export interface ConfirmOptions {
  title: string
  content?: string | VNode
  okText?: string
  cancelText?: string
  /** red OK button (destructive actions) */
  danger?: boolean
}

/** Promise-based confirm dialog: true = OK, false = cancel / closed. Replaces window.confirm. */
export function confirm(o: ConfirmOptions): Promise<boolean> {
  return new Promise((resolve) => {
    let done = false
    const finish = (v: boolean) => {
      if (!done) {
        done = true
        resolve(v)
      }
    }
    holder.modal.confirm({
      title: o.title,
      content: o.content,
      okText: o.okText ?? '确定',
      cancelText: o.cancelText ?? '取消',
      okButtonProps: o.danger ? { danger: true } : undefined,
      autoFocusButton: o.danger ? 'cancel' : 'ok',
      onOk: () => finish(true),
      onCancel: () => finish(false),
      afterClose: () => finish(false),
    })
  })
}

let undoSeq = 0

/**
 * 「{label} · 已生效  撤销」 toast for 6 s. Clicking 撤销 closes it and runs onUndo.
 */
export function undoToast(label: string, onUndo: () => void | Promise<void>, duration = 6): void {
  const key = `sy-undo-${++undoSeq}`
  holder.message.open({
    key,
    type: 'success',
    duration,
    content: h('span', { class: 'sy-undo-toast' }, [
      `${label} · 已生效`,
      h('a', {
        role: 'button',
        tabindex: 0,
        style: 'margin-inline-start: 12px; font-weight: 500',
        onClick: () => {
          holder.message.destroy(key)
          void onUndo()
        },
      }, '撤销'),
    ]),
  })
}

/** key of the global "校验失败" problems notification (main.ts); editors close it on 撤销 */
export const PROBLEMS_NOTICE_KEY = 'sy-problems'

/** close a stale "校验失败" notification (the draft it complained about is gone) */
export function closeProblemsNotice(): void {
  holder.notification.destroy(PROBLEMS_NOTICE_KEY)
}

export const feedback = {
  get message(): MessageApi { return holder.message },
  get notification(): NotificationApi { return holder.notification },
  get modal(): ModalApi { return holder.modal },
  confirm,
  undoToast,
}
