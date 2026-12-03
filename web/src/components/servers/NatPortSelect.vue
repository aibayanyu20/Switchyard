<script setup lang="ts">
import type { NatPort } from '@/api/types'
import { computed } from 'vue'
import { natPortLabel, natUsable } from '@/utils/natPorts'

/** Pick one forwarded port of a NAT machine (value = the local port, 0 = none). */
const value = defineModel<number>({ required: true })
const props = withDefaults(defineProps<{
  ports: readonly NatPort[]
  sshPort: number
  /** lowest local port (the relay needs 1024) */
  min?: number
  /** label of the 「自动」 choice; '' = no such choice */
  autoText?: string
  disabled?: boolean
  status?: 'error'
  ariaLabel?: string
}>(), { min: 1, autoText: '', disabled: false, status: undefined, ariaLabel: '端口' })
const options = computed(() => [
  ...(props.autoText ? [{ value: 0, label: props.autoText }] : []),
  ...props.ports.filter(p => natUsable(p, props.sshPort) && p.local >= props.min).map(p => ({ value: p.local, label: natPortLabel(p) })),
])
</script>

<template>
  <a-select
    :value="value || autoText ? value : undefined"
    :options="options"
    :disabled="disabled"
    :status="status"
    :aria-label="ariaLabel"
    size="small"
    placeholder="没有可用端口"
    class="w-full"
    @update:value="(v: any) => (value = Number(v) || 0)"
  />
</template>
