<script setup lang="ts">
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError } from '@/api'
import AuthCard from '@/components/auth/AuthCard.vue'
import { useAuthStore } from '@/stores/auth'

const auth = useAuthStore()
const route = useRoute()
const router = useRouter()
const loading = ref(false)
const error = ref('')

async function submit(password: string) {
  loading.value = true
  error.value = ''
  try {
    await auth.login(password)
    const redirect = typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/') ? route.query.redirect : '/'
    await router.replace(redirect)
  }
  catch (e) {
    error.value = e instanceof ApiError ? (e.status === 401 ? '密码错误' : e.message) : '登录失败'
  }
  finally {
    loading.value = false
  }
}
</script>

<template>
  <AuthCard title="登录" subtitle="输入管理员密码以管理设备、节点与分流规则。" submit-text="登录" :loading="loading" :error="error" @submit="submit" />
</template>
