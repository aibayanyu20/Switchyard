import type { Relay } from '@/api/types'
import { reactive } from 'vue'
import { serversApi } from '@/api'
import { feedback } from '@/utils/feedback'
import { canCheckServerSSH } from '@/utils/serverStatus'

export function useServerSSHCheck() {
  const checkingSSH = reactive(new Set<number>())

  async function checkSSH(server: Relay) {
    if (!canCheckServerSSH(server) || checkingSSH.has(server.id))
      return
    checkingSSH.add(server.id)
    try {
      await serversApi.checkSSH(server.id)
      feedback.message.success(`${server.name}：SSH 登录成功`)
    }
    catch (e) {
      feedback.message.error(`${server.name}：${e instanceof Error ? e.message : String(e)}`)
    }
    finally {
      checkingSSH.delete(server.id)
    }
  }

  return { checkingSSH, checkSSH }
}
