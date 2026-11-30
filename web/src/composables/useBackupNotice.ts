import { backupApi } from '@/api'
import { BACKUP_SEEN_KEY, restoreNotice } from '@/utils/backup'
import { feedback } from '@/utils/feedback'

/**
 * 从备份恢复 ends every session with a restart. Once logged in again (AppLayout), say how
 * the last restore went — once per restore (localStorage remembers its restoredAt).
 */
export function useBackupNotice(): void {
  void (async () => {
    let last
    try {
      last = await backupApi.last({ silent: true, noAuthRedirect: true })
    }
    catch {
      return // older server without the endpoint, or offline: nothing to say
    }
    let seen: string | null = null
    try {
      seen = localStorage.getItem(BACKUP_SEEN_KEY)
    }
    catch {}
    const n = restoreNotice(last, seen, Date.now())
    if (!n)
      return
    try {
      localStorage.setItem(BACKUP_SEEN_KEY, last.restoredAt)
    }
    catch {}
    if (n.ok)
      feedback.notification.success({ title: n.text, description: '请检查一下服务器、节点和设备是否都在。', duration: 8 })
    else
      feedback.notification.warning({ title: '从备份恢复没有成功', description: n.text, duration: 0 })
  })()
}
