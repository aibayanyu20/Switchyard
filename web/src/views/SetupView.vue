<script setup lang="ts">
import { ref } from 'vue'
import { useRouter } from 'vue-router'
import AuthCard from '@/components/auth/AuthCard.vue'
import { useAuthStore } from '@/stores/auth'
import { feedback } from '@/utils/feedback'

const auth = useAuthStore()
const router = useRouter()
const loading = ref(false)

async function submit(password: string) {
  loading.value = true
  try {
    await auth.setup(password)
    feedback.message.success('管理员密码已设置')
    await router.replace('/')
  }
  catch {
    // 409 etc. already surfaced; refresh state in case someone else finished setup
    await auth.refresh().catch(() => undefined)
  }
  finally {
    loading.value = false
  }
}
</script>

<template>
  <AuthCard
    title="初始化 Switchyard"
    subtitle="首次使用，请设置管理员密码（至少 8 个字符）。"
    submit-text="完成设置"
    confirm
    :loading="loading"
    @submit="submit"
  />
</template>
