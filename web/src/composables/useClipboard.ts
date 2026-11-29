import { feedback } from '@/utils/feedback'

/**
 * textarea + execCommand('copy'). The textarea goes inside the open dialog (if any): a modal's
 * focus trap would otherwise pull focus back out of a textarea appended to <body>.
 */
function legacyCopy(text: string): boolean {
  const host = document.activeElement?.closest('.ant-modal-wrap, .ant-drawer, [role="dialog"]') ?? document.body
  const ta = document.createElement('textarea')
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '0'
  ta.style.left = '0'
  ta.style.opacity = '0'
  host.appendChild(ta)
  const prev = document.activeElement as HTMLElement | null
  try {
    ta.focus({ preventScroll: true })
    ta.select()
    return document.execCommand('copy')
  }
  catch {
    return false
  }
  finally {
    ta.remove()
    prev?.focus?.({ preventScroll: true })
  }
}

/** select the text of an input / element so the user can press ⌘C / Ctrl+C */
function selectForUser(target: HTMLInputElement | HTMLTextAreaElement | HTMLElement | null | undefined): void {
  if (!target)
    return
  if (target instanceof HTMLInputElement || target instanceof HTMLTextAreaElement) {
    target.focus()
    target.select()
    return
  }
  const sel = window.getSelection()
  if (!sel)
    return
  const range = document.createRange()
  range.selectNodeContents(target)
  sel.removeAllRanges()
  sel.addRange(range)
}

export function useClipboard() {
  /**
   * Copy with the Clipboard API, falling back to execCommand when it is unavailable (plain-http
   * LAN access) or rejects (permission denied / document not focused). If both fail, `select`
   * (e.g. the link input) is selected so the user can copy it by hand.
   */
  async function copy(text: string, what = '内容', select?: HTMLInputElement | HTMLTextAreaElement | HTMLElement | null): Promise<boolean> {
    let ok = false
    if (navigator.clipboard && window.isSecureContext) {
      try {
        await navigator.clipboard.writeText(text)
        ok = true
      }
      catch {}
    }
    if (!ok)
      ok = legacyCopy(text)
    if (ok) {
      feedback.message.success(`已复制${what}`)
      return true
    }
    selectForUser(select)
    feedback.message.error(select ? '复制失败，已选中文字，请按 Ctrl+C / ⌘C 复制' : '复制失败，请手动选择复制')
    return false
  }
  return { copy }
}
