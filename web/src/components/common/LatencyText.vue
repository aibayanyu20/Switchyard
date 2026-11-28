<script setup lang="ts">
import { computed } from 'vue'
import { latencyLevel, latencyText } from '@/utils/format'

const props = defineProps<{ ms: number | null | undefined }>()
const cls = computed(() => `lat-${latencyLevel(props.ms)}`)
</script>

<template>
  <span class="mono" :class="cls">{{ latencyText(ms) }}</span>
</template>
