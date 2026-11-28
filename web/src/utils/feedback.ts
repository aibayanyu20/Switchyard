import { App, message as staticMessage, notification as staticNotification } from 'antdv-next'

type AppContext = ReturnType<typeof App.useApp>
type MessageApi = AppContext['message']
type NotificationApi = AppContext['notification']

/**
 * Theme-aware message/notification instances. FeedbackBridge (rendered inside
 * <a-app>) replaces the static fallbacks with the App.useApp() ones so that
 * non-component code (the http client, stores) can show feedback.
 */
const holder = {
  message: staticMessage as unknown as MessageApi,
  notification: staticNotification as unknown as NotificationApi,
}

export function setFeedback(ctx: Pick<AppContext, 'message' | 'notification'>): void {
  holder.message = ctx.message
  holder.notification = ctx.notification
}

export const feedback = {
  get message(): MessageApi { return holder.message },
  get notification(): NotificationApi { return holder.notification },
}
