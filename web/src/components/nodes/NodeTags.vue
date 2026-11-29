<script setup lang="ts">
import type { Node } from '@/api/types'
import { protocolTone } from '@/utils/cards'

/** protocol · transport · security chips; the one look for cards, tables and the import preview */
defineProps<{ node: Pick<Node, 'protocol' | 'transport' | 'security'> }>()
</script>

<template>
  <span class="inline-flex flex-wrap items-center gap-1">
    <span class="sy-chip mono" :class="`sy-chip-${protocolTone(node.protocol || '')}`">{{ node.protocol || '?' }}</span>
    <span v-if="node.transport" class="sy-chip mono">{{ node.transport }}</span>
    <span v-if="node.security" class="sy-chip mono" :class="node.security === 'reality' ? 'sy-chip-signal' : ''">{{ node.security === 'reality' ? 'Reality' : node.security }}</span>
  </span>
</template>
