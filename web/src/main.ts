import dayjs from 'dayjs'
import { createPinia } from 'pinia'
import { createApp } from 'vue'
import { configureHttp } from '@/api'
import { router } from '@/router'
import { useApplyStore } from '@/stores/apply'
import { useAuthStore } from '@/stores/auth'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { feedback, PROBLEMS_NOTICE_KEY } from '@/utils/feedback'
import App from './App.vue'
import 'dayjs/locale/zh-cn'
import 'antdv-next/dist/reset.css'
// Fonts are bundled (latin subsets only; CJK uses system fonts) so the UI
// works on a LAN without internet access.
import '@fontsource/ibm-plex-sans/latin-400.css'
import '@fontsource/ibm-plex-sans/latin-500.css'
import '@fontsource/ibm-plex-sans/latin-600.css'
import '@fontsource/jetbrains-mono/latin-400.css'
import '@fontsource/jetbrains-mono/latin-500.css'
import 'virtual:uno.css'
import './styles/global.css'

// the date pickers take month / weekday names from dayjs (antdv-next's zh_CN covers the rest)
dayjs.locale('zh-cn')

const app = createApp(App)
const pinia = createPinia()
app.use(pinia)
app.use(router)

configureHttp({
  onUnauthorized: () => {
    // 一键升级: the restart ended the session; the upgrade dialog reloads into /login itself
    if (useUiStore(pinia).upgrading)
      return
    useAuthStore(pinia).markLoggedOut()
    const cur = router.currentRoute.value
    if (cur.name !== 'login')
      void router.push({ name: 'login', query: cur.fullPath !== '/' ? { redirect: cur.fullPath } : {} })
  },
  onError: (err) => {
    if (err.problems.length) {
      const hint = err.problems.some(p => p.includes('正则')) ? ['（正则用 Go RE2 语法：不支持 (?=…) 等前后瞻和 \\1 反向引用）'] : []
      feedback.notification.error({
        // one key: a newer error replaces it, and 撤销修改 can close it (PROBLEMS_NOTICE_KEY)
        key: PROBLEMS_NOTICE_KEY,
        title: err.message,
        description: [...err.problems, ...hint].join('\n'),
        duration: 8,
        style: { whiteSpace: 'pre-line' },
      })
    }
    else {
      feedback.message.error(err.message)
    }
  },
  isOffline: () => useUiStore(pinia).offline || useUiStore(pinia).upgrading,
  onApply: (a, opts) => {
    useApplyStore(pinia).report(a, { toast: !opts.quietApply })
    void useStatusStore(pinia).load()
  },
})

app.mount('#app')
