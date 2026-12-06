<script setup lang="ts">
import type { Node } from '@/api/types'
import { computed } from 'vue'
import { protocolChips } from './nodeUtils'

/**
 * protocol · transport · security chips; the one look for tiles, tables and the import preview:
 * neutral (no per-protocol hue: colour is kept for the route and problems), 「TLS」 / 「Reality」.
 */
const props = defineProps<{ node: Pick<Node, 'protocol' | 'transport' | 'security'> }>()
const chips = computed(() => protocolChips(props.node))
</script>

<template>
  <span class="inline-flex flex-wrap items-center gap-1">
    <span v-for="c in chips" :key="c.key" class="sy-chip">{{ c.text }}</span>
  </span>
</template>
