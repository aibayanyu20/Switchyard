<script setup lang="ts">
import type { Node } from '@/api/types'
import { CloudDownloadOutlined } from '@antdv-next/icons'
import { RouterLink } from 'vue-router'

/** 「外部订阅 · 某机场」 (+ 「已从订阅移除」) on nodes refreshed by an external subscription (v0.10). */
defineProps<{ node: Pick<Node, 'extSubId' | 'extSubName' | 'extRemoved'> }>()
</script>

<template>
  <template v-if="node.extSubId">
    <a-tooltip title="由外部订阅自动更新：协议、地址和密码跟着订阅走，这里只能改名、启用和节点规则">
      <RouterLink :to="{ name: 'subscriptions', query: { tab: 'external', ext: String(node.extSubId) } }" class="sy-chip sy-chip-accent sy-extb">
        <CloudDownloadOutlined />
        <span class="truncate">外部订阅 · {{ node.extSubName || `#${node.extSubId}` }}</span>
      </RouterLink>
    </a-tooltip>
    <a-tooltip v-if="node.extRemoved" title="订阅里已经没有这个节点，但还有设备或规则在用，所以先停用保留。改掉引用后可以在外部订阅里刷新或删除。">
      <span class="sy-chip sy-chip-warn">已从订阅移除</span>
    </a-tooltip>
  </template>
</template>

<style scoped>
.sy-extb {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  min-width: 0;
  text-decoration: none;
}
</style>
