<script setup lang="ts">
import { storeToRefs } from 'pinia'
import { useApplyStore } from '@/stores/apply'

const applyStore = useApplyStore()
const { banner, reapplying } = storeToRefs(applyStore)
</script>

<template>
  <a-alert
    v-if="banner"
    :type="banner.type"
    show-icon
    banner
    closable
    class="apply-banner"
    @close="applyStore.dismiss()"
  >
    <template #title>
      <span class="font-500">{{ banner.title }}</span>
    </template>
    <template v-if="banner.detail" #description>
      <pre class="apply-detail">{{ banner.detail }}</pre>
    </template>
    <template #action>
      <a-space :size="6" wrap>
        <RouterLink v-if="banner.gateway" :to="{ name: 'gateway' }" @click="applyStore.dismiss()">
          <a-button size="small" type="primary" ghost>
            查看旁路由检查
          </a-button>
        </RouterLink>
        <a-button size="small" :loading="reapplying" @click="applyStore.reapply()">
          重新应用
        </a-button>
      </a-space>
    </template>
  </a-alert>
</template>

<style scoped>
.apply-detail {
  margin: 4px 0 0;
  font-family: var(--sy-font-mono);
  font-size: 12px;
  white-space: pre-wrap;
  word-break: break-word;
  max-height: 160px;
  overflow: auto;
}
</style>
