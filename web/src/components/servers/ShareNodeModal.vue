<script setup lang="ts">
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import ShareNodePanel from './ShareNodePanel.vue'

/**
 * 分享节点 as a single modal (node cards, server page). v0.18: the body lives in ShareNodePanel;
 * the share data is fetched while open and dropped when closed (the panel unmounts).
 */
defineProps<{ nodeId: number | null, nodeName?: string }>()
const open = defineModel<boolean>('open', { required: true })
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`分享节点${nodeName ? ` · ${nodeName}` : ''}`" :width="600" mask-closable>
    <ShareNodePanel v-if="open" :node-id="nodeId" />
  </ResponsiveDialog>
</template>
