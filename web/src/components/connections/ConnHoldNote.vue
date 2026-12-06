<script setup lang="ts">
/** v0.32 above a 连接 page table on page 2+: the rows hold still there (usePageHold) */
defineProps<{ page: number }>()
const emit = defineEmits<{ back: [] }>()
</script>

<template>
  <p class="sy-hold text-caption" role="status">
    <span>正在看第 {{ page }} 页：这一页先不刷新，免得列表在眼前跳动</span>
    <a-button type="link" size="small" class="sy-hold-btn" @click="emit('back')">
      回到第 1 页
    </a-button>
  </p>
</template>

<style scoped>
.sy-hold {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin: 0 0 8px;
  color: var(--sy-muted);
}
.sy-hold-btn {
  height: 20px;
  padding: 0;
}
</style>
