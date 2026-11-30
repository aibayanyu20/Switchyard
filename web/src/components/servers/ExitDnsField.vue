<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { CUSTOM_KEY, EXIT_DNS_PRESETS, exitDnsKey, exitDnsProblem } from '@/utils/exitDns'

/**
 * 出口 DNS (v0.13): which resolver the exit server uses for the sites it
 * visits. A preset or a custom address; '' = the server's own system DNS.
 */
const value = defineModel<string>({ required: true })
defineProps<{ disabled?: boolean }>()

// 自定义 stays selected while its box is empty or holds a preset value, but
// only for values this field produced itself: a value set from outside
// (undo, save, another server) re-picks the matching choice
const key = ref(exitDnsKey(value.value))
let own: string | null = null
function emitValue(v: string) {
  own = v
  value.value = v
}
watch(value, (v) => {
  if (v !== own)
    key.value = exitDnsKey(v)
  own = null
})
const options = [
  ...EXIT_DNS_PRESETS.map(p => ({ value: p.key, label: p.label })),
  { value: CUSTOM_KEY, label: '自定义' },
]
function onKey(k: string) {
  key.value = k
  const p = EXIT_DNS_PRESETS.find(x => x.key === k)
  if (p)
    emitValue(p.value)
  else if (exitDnsKey(value.value) !== CUSTOM_KEY)
    emitValue('')
}
const custom = computed(() => key.value === CUSTOM_KEY)
const problem = computed(() => (custom.value ? exitDnsProblem(value.value) : ''))
const hint = computed(() => EXIT_DNS_PRESETS.find(p => p.key === key.value)?.hint ?? '支持 1.1.1.1、tls://、https://…/dns-query、quic:// 等写法')
defineExpose({ problem })
</script>

<template>
  <div class="grid gap-2">
    <a-select :value="key" :options="options" :disabled="disabled" class="w-full max-w-[280px]" aria-label="出口 DNS" @change="(k: any) => onKey(String(k))" />
    <a-input
      v-if="custom"
      :value="value"
      :disabled="disabled"
      :maxlength="512"
      :status="problem && value ? 'error' : undefined"
      class="mono max-w-[360px]"
      placeholder="例如 tls://1.1.1.1、https://dns.google/dns-query"
      aria-label="自定义出口 DNS 地址"
      @update:value="(v: string) => emitValue(v ?? '')"
    />
    <span class="text-caption" :class="problem && value ? 'text-sy-bad' : 'text-sy-faint'">{{ problem && value ? problem : hint }}</span>
  </div>
</template>
