<script setup lang="ts">
import { ImportOutlined } from '@antdv-next/icons'

const emit = defineEmits<{ import: [], create: [] }>()
</script>

<template>
  <a-card variant="borderless">
    <a-result status="info" title="还没有节点">
      <template #icon>
        <ImportOutlined class="color-ant-primary" />
      </template>
      <template #subTitle>
        <div class="grid gap-1">
          <span>节点 = 你购买或自建的代理服务器。导入后，设备才能通过它访问外网。</span>
          <span class="color-ant-text-tertiary">有机场的「订阅链接」最省事；也可以粘贴 vless:// trojan:// 这类分享链接。</span>
        </div>
      </template>
      <template #extra>
        <a-space wrap>
          <a-button type="primary" size="large" @click="emit('import')">
            <template #icon>
              <ImportOutlined />
            </template>
            导入节点
          </a-button>
          <a-button size="large" @click="emit('create')">
            手动填写
          </a-button>
        </a-space>
      </template>
    </a-result>
  </a-card>
</template>
