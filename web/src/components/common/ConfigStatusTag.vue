<script setup lang="ts">
import type { ApplyStatus } from '@/api/types'
import { computed } from 'vue'
import { applyStatusText } from '@/stores/apply'

const props = defineProps<{ status: ApplyStatus }>()
const color = computed(() => ({
  applied: 'success',
  skipped: 'warning',
  check_failed: 'error',
  start_failed: 'error',
  invalid: 'error',
})[props.status] ?? 'default')
const text = computed(() => props.status === 'skipped' ? '已跳过（无 sing-box）' : applyStatusText(props.status))
</script>

<template>
  <a-tag :color="color" :bordered="false">
    {{ text }}
  </a-tag>
</template>
