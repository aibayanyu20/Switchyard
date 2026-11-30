import { statusApi, upgradeApi } from '@/api'
import { feedback } from '@/utils/feedback'
import { UPGRADE_TARGET_KEY, upgradeStateText } from '@/utils/upgrade'

/**
 * After 一键升级 the restart ends the session: UpgradeDialog leaves the target version in
 * sessionStorage and reloads into /login. Once logged in again (AppLayout), confirm the
 * running version: 「已升级到 vX」, or say what went wrong.
 */
export function useUpgradeNotice(): void {
  let target: string | null = null
  try {
    target = sessionStorage.getItem(UPGRADE_TARGET_KEY)
    if (target)
      sessionStorage.removeItem(UPGRADE_TARGET_KEY)
  }
  catch {}
  if (!target)
    return
  const want = target
  void (async () => {
    try {
      const st = await statusApi.get({ silent: true })
      if (st.version === want) {
        feedback.message.success(`已升级到 ${want}`)
        return
      }
      const up = await upgradeApi.status({ silent: true })
      if (up.state === 'failed' || up.state === 'rolled_back') {
        feedback.notification.warning({ title: upgradeStateText(up.state), description: up.error || '详见 系统设置 → 运行状态', duration: 10 })
        return
      }
      feedback.message.warning(`当前版本是 ${st.version}，没有升级到 ${want}`)
    }
    catch {}
  })()
}
