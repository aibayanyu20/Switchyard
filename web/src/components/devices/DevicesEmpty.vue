<script setup lang="ts">
import { DesktopOutlined, PlusOutlined } from '@antdv-next/icons'

/** Friendly empty state shown when no device exists yet. */
const emit = defineEmits<{ add: [] }>()
</script>

<template>
  <a-empty class="py-10">
    <template #image>
      <div class="sy-empty-icon">
        <DesktopOutlined />
      </div>
    </template>
    <template #description>
      <div class="text-[15px] font-600 color-ant-text mb-1">
        还没有设备
      </div>
      <div class="text-[13px] color-ant-text-tertiary max-w-[420px] mx-auto leading-relaxed">
        每台要上网的手机、电脑、电视或虚拟机（VM）都算一个设备。用旁路由接入只需把它的网关改成本服务器；用代理账号接入会得到专属的用户名密码和一键复制的命令。
      </div>
    </template>
    <a-button type="primary" @click="emit('add')">
      <template #icon>
        <PlusOutlined />
      </template>
      添加设备
    </a-button>
  </a-empty>
</template>

<style scoped>
.sy-empty-icon {
  display: inline-grid;
  place-items: center;
  width: 64px;
  height: 64px;
  border-radius: 16px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 30px;
}
</style>
