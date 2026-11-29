<script setup lang="ts">
import { useRoute, useRouter } from 'vue-router'
import LoginForm from '@/components/auth/LoginForm.vue'
import AuthShell from '@/components/ui/AuthShell.vue'

const route = useRoute()
const router = useRouter()

function done() {
  const r = route.query.redirect
  const target = typeof r === 'string' && r.startsWith('/') && !r.startsWith('//') ? r : '/'
  void router.replace(target)
}
</script>

<template>
  <AuthShell>
    <LoginForm @done="done" />
  </AuthShell>
</template>
