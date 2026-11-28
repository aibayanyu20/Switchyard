<script setup lang="ts">
import { ref } from 'vue'
import ConfigViewer from '@/components/system/ConfigViewer.vue'
import PasswordForm from '@/components/system/PasswordForm.vue'
import SettingsForm from '@/components/system/SettingsForm.vue'
import VersionHistory from '@/components/system/VersionHistory.vue'

const tab = ref('settings')
const items = [
  { key: 'settings', label: '设置' },
  { key: 'config', label: '当前配置' },
  { key: 'versions', label: '版本历史' },
  { key: 'password', label: '管理员密码' },
]
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      系统
    </h2>
  </div>
  <a-card variant="borderless">
    <a-tabs v-model:active-key="tab" :items="items" destroy-on-hidden>
      <template #contentRender="{ item }">
        <SettingsForm v-if="item.key === 'settings'" />
        <ConfigViewer v-else-if="item.key === 'config'" />
        <VersionHistory v-else-if="item.key === 'versions'" />
        <PasswordForm v-else-if="item.key === 'password'" />
      </template>
    </a-tabs>
  </a-card>
</template>
