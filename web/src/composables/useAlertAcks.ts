import type { ServerAlert } from '@/utils/serverAlerts'
import { ref } from 'vue'
import { mergeSeen, readSeen, writeSeen } from '@/utils/serverAlerts'

/**
 * v0.31 which messages of a server were opened in this tab (sessionStorage `sy-alert-ack:<id>` =
 * a JSON list of their signatures, alertSig). One map per page load, so the card and the table row
 * of a server agree. Storage off or full: the map alone (the pulse comes back after a reload).
 */
const acks = ref<Record<number, string[]>>({})

function store(): Storage | undefined {
  try {
    return typeof sessionStorage === 'undefined' ? undefined : sessionStorage
  }
  catch {
    return undefined
  }
}

export function useAlertAcks() {
  function get(id: number): string[] | null {
    return acks.value[id] ?? readSeen(store(), id)
  }
  /** the list was opened: its messages are read */
  function set(id: number, alerts: readonly ServerAlert[]) {
    const prev = get(id)
    const next = mergeSeen(prev, alerts)
    if (prev && prev.join('\n') === next.join('\n'))
      return
    acks.value = { ...acks.value, [id]: next }
    writeSeen(store(), id, next)
  }
  return { get, set }
}
