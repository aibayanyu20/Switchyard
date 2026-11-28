<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { computed } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'

const props = defineProps<{ value: OutboundRef, saving: boolean }>()
const emit = defineEmits<{ change: [v: OutboundRef] }>()

function onChange(v: OutboundRef | undefined) {
  if (v)
    emit('change', v)
}

const meaning = computed(() => {
  if (props.value === 'direct')
    return '现在：其余网站都直接访问，不走代理。'
  if (props.value === 'block')
    return '现在：其余网站全部禁止访问，只有规则里放行的才能上网。'
  return '现在：其余网站都通过这个节点访问。'
})
</script>

<template>
  <a-card title="默认出口" variant="borderless">
    <div class="text-[13px] mb-2">
      没有命中任何规则时走：
    </div>
    <OutboundSelect :value="value" class="w-full" :disabled="saving" @update:value="onChange" />
    <div class="text-[12.5px] color-ant-text-secondary mt-2">
      {{ meaning }}
    </div>
    <div class="text-[12px] color-ant-text-tertiary mt-1">
      选「直连」= 不走代理；选一个节点 = 通过它访问。改完立即生效。
    </div>
  </a-card>
</template>
