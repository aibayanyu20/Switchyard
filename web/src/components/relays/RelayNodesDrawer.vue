<script setup lang="ts">
import type { Relay } from '@/api/types'
import { useMediaQuery } from '@/composables/useMediaQuery'
import WizardNodesStep from './WizardNodesStep.vue'

/** 选择节点 for an existing relay (same UI as the wizard's last step). */
defineProps<{ relay: Relay | null }>()
const open = defineModel<boolean>('open', { required: true })
const mobile = useMediaQuery('(max-width: 767px)')
</script>

<template>
  <a-drawer v-model:open="open" :title="`选择经由「${relay?.name ?? ''}」的节点`" :size="mobile ? '100%' : 720" destroy-on-hidden>
    <WizardNodesStep v-if="relay" :relay="relay" @skip="open = false" />
  </a-drawer>
</template>
