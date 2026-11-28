<script setup lang="ts">
import { onBeforeUnmount, ref } from 'vue'
import { useRouter } from 'vue-router'
import AppSidebar from '@/components/common/AppSidebar.vue'
import ApplyBanner from '@/components/common/ApplyBanner.vue'
import { useAuthStore } from '@/stores/auth'
import { useNodesStore } from '@/stores/nodes'
import { useStatusStore } from '@/stores/status'

const collapsed = ref(false)
const router = useRouter()
const auth = useAuthStore()
const stopPoll = useStatusStore().poll()
onBeforeUnmount(stopPoll)
void useNodesStore().ensure()

async function logout() {
  await auth.logout()
  await router.push({ name: 'login' })
}
</script>

<template>
  <a-layout class="min-h-screen">
    <a-layout-sider
      v-model:collapsed="collapsed"
      theme="light"
      :width="220"
      :collapsed-width="64"
      breakpoint="lg"
      collapsible
      :trigger="null"
      class="sy-sider"
    >
      <AppSidebar :collapsed="collapsed" @logout="logout" />
    </a-layout-sider>
    <a-layout>
      <ApplyBanner />
      <a-layout-content class="p-4 md:p-6 min-w-0">
        <router-view />
      </a-layout-content>
    </a-layout>
  </a-layout>
</template>

<style scoped>
.sy-sider {
  border-right: 1px solid var(--sy-line);
  background: var(--sy-surface) !important;
}
.sy-sider :deep(.ant-layout-sider-children) {
  position: sticky;
  top: 0;
  height: 100vh;
}
</style>
