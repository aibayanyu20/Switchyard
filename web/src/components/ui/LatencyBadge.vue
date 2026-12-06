<script setup lang="ts">
import { LoadingOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { latencyTone } from '@/utils/status'

/** "86 ms" ok < 300 / warn < 800 / bad; 「超时」 bad (or `failText`, e.g. 连接被拒绝); 「未测速」 neutral; spinner while testing. */
const props = defineProps<{ ms?: number | null, timeout?: boolean, testing?: boolean, failText?: string }>()

const view = computed(() => {
  if (props.testing)
    return { tone: 'busy', text: '测速中' }
  if (props.timeout || (typeof props.ms === 'number' && props.ms < 0))
    return { tone: 'bad', text: props.failText || '超时' }
  if (props.ms === null || props.ms === undefined)
    return { tone: 'neutral', text: '未测速' }
  return { tone: latencyTone(props.ms), text: `${props.ms} ms` }
})
</script>

<template>
  <span class="sy-lat sy-num" :class="`sy-tone-${view.tone}`">
    <LoadingOutlined v-if="testing" aria-hidden="true" />
    <span v-else class="sy-lat-dot" aria-hidden="true" />
    {{ view.text }}
  </span>
</template>

<style scoped>
.sy-lat {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: 12px;
  line-height: 20px;
  white-space: nowrap;
  color: var(--tone);
}
.sy-tone-neutral {
  color: var(--sy-faint);
}
.sy-lat-dot {
  width: 6px;
  height: 6px;
  border-radius: 999px;
  background: currentColor;
}
</style>
