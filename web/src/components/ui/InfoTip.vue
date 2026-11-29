<script setup lang="ts">
import { QuestionCircleOutlined } from '@antdv-next/icons'

/** Longer explanations behind a ? icon (helper text under a field is max one line). */
defineProps<{ text: string }>()
</script>

<template>
  <a-tooltip :title="text">
    <span class="sy-infotip" role="img" tabindex="0" :aria-label="text">
      <QuestionCircleOutlined />
    </span>
  </a-tooltip>
</template>

<style scoped>
.sy-infotip {
  display: inline-flex;
  align-items: center;
  margin-inline-start: 4px;
  color: var(--sy-faint);
  cursor: help;
  font-size: 13px;
  vertical-align: -1px;
}
.sy-infotip:hover {
  color: var(--sy-muted);
}
</style>
