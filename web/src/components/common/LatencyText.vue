<script setup lang="ts">
import LatencyBadge from '@/components/ui/LatencyBadge.vue'

/** Legacy wrapper kept for existing callers: renders LatencyBadge. */
defineProps<{ ms: number | null | undefined }>()
</script>

<template>
  <LatencyBadge :ms="ms" />
</template>
