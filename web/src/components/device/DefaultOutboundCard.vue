<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import OutboundSelect from '@/components/common/OutboundSelect.vue'

defineProps<{ value: OutboundRef, saving: boolean }>()
const emit = defineEmits<{ change: [v: OutboundRef] }>()

function onChange(v: OutboundRef | undefined) {
  if (v)
    emit('change', v)
}
</script>

<template>
  <a-card title="默认出口" variant="borderless">
    <OutboundSelect :value="value" class="w-full" :disabled="saving" @update:value="onChange" />
    <div class="text-[12px] color-ant-text-tertiary mt-2">
      没有任何规则命中时，流量走这里。
    </div>
  </a-card>
</template>
