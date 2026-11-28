<script setup lang="ts">
import type { Node } from '@/api/types'

defineProps<{ node: Pick<Node, 'protocol' | 'transport' | 'security'> }>()
</script>

<template>
  <span class="inline-flex flex-wrap gap-1">
    <a-tag color="blue" :bordered="false" class="mono m-0!">{{ node.protocol || '?' }}</a-tag>
    <a-tag v-if="node.transport" :bordered="false" class="mono m-0!">{{ node.transport }}</a-tag>
    <a-tag v-if="node.security" :color="node.security === 'reality' ? 'gold' : 'default'" :bordered="false" class="mono m-0!">{{ node.security }}</a-tag>
  </span>
</template>
