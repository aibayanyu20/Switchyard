import { createPinia } from 'pinia'
import { createApp } from 'vue'
import { configureHttp } from '@/api'
import { router } from '@/router'
import { useApplyStore } from '@/stores/apply'
import { useAuthStore } from '@/stores/auth'
import { useStatusStore } from '@/stores/status'
import { feedback } from '@/utils/feedback'
import App from './App.vue'
import 'antdv-next/dist/reset.css'
import 'virtual:uno.css'
import './styles/global.css'

const app = createApp(App)
const pinia = createPinia()
app.use(pinia)
app.use(router)

configureHttp({
  onUnauthorized: () => {
    useAuthStore(pinia).markLoggedOut()
    const cur = router.currentRoute.value
    if (cur.name !== 'login')
      void router.push({ name: 'login', query: cur.fullPath !== '/' ? { redirect: cur.fullPath } : {} })
  },
  onError: (err) => {
    if (err.problems.length) {
      feedback.notification.error({
        title: err.message,
        description: err.problems.join('\n'),
        duration: 8,
        style: { whiteSpace: 'pre-line' },
      })
    }
    else {
      feedback.message.error(err.message)
    }
  },
  onApply: (a) => {
    useApplyStore(pinia).report(a)
    void useStatusStore(pinia).load()
  },
})

app.mount('#app')
