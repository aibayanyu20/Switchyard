import type { Ref } from 'vue'
import { onBeforeUnmount, onMounted, ref } from 'vue'

/**
 * The content width of `el` (0 until mounted), kept up to date with a ResizeObserver: a table picks
 * its columns by its own width (the sider and the page width decide it, not the window).
 */
export function useElementWidth(el: Ref<HTMLElement | null>) {
  const width = ref(0)
  let observer: ResizeObserver | undefined
  onMounted(() => {
    if (!el.value)
      return
    width.value = el.value.clientWidth
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(([e]) => { width.value = e?.contentRect.width ?? width.value })
      observer.observe(el.value)
    }
  })
  onBeforeUnmount(() => observer?.disconnect())
  return width
}
