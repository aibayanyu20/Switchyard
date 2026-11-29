<script setup lang="ts">
/** Loading placeholder for lists: card grid or table-like rows. */
withDefaults(defineProps<{ rows?: number, variant?: 'card' | 'row' }>(), { rows: 3, variant: 'card' })
</script>

<template>
  <div v-if="variant === 'card'" class="sy-card-grid" aria-busy="true" aria-label="加载中">
    <div v-for="i in rows" :key="i" class="sy-skel-card">
      <a-skeleton active :title="{ width: '40%' }" :paragraph="{ rows: 2 }" />
    </div>
  </div>
  <div v-else class="sy-skel-rows" aria-busy="true" aria-label="加载中">
    <div v-for="i in rows" :key="i" class="sy-skel-row">
      <a-skeleton active :title="false" :paragraph="{ rows: 1, width: '100%' }" />
    </div>
  </div>
</template>

<style scoped>
.sy-skel-card {
  padding: 20px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
}
.sy-skel-rows {
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  overflow: hidden;
}
.sy-skel-row {
  padding: 14px 16px;
}
.sy-skel-row + .sy-skel-row {
  border-top: 1px solid var(--sy-line);
}
</style>
