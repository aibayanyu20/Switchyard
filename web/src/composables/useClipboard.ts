import { feedback } from '@/utils/feedback'

export function useClipboard() {
  async function copy(text: string, what = '内容') {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text)
      }
      else {
        // fallback for plain-http LAN access (clipboard API needs a secure context)
        const ta = document.createElement('textarea')
        ta.value = text
        ta.setAttribute('readonly', '')
        ta.style.position = 'fixed'
        ta.style.opacity = '0'
        document.body.appendChild(ta)
        ta.select()
        document.execCommand('copy')
        document.body.removeChild(ta)
      }
      feedback.message.success(`已复制${what}`)
    }
    catch {
      feedback.message.error('复制失败，请手动选择复制')
    }
  }
  return { copy }
}
