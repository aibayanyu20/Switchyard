<script setup lang="ts">
import { computed, ref } from 'vue'
import { parseIdentifiers } from '@/utils/gateway'

/**
 * 旁路由 identifiers: IP / CIDR tags and MAC tags. Each entry is validated and canonicalised as it
 * is typed; a MAC typed into the IP box moves to the MAC box. Invalid entries are dropped with
 * the reason shown underneath.
 */
const props = withDefaults(defineProps<{ ips: string[], macs: string[], required?: boolean, compact?: boolean }>(), { required: false, compact: false })
/** one event carrying both lists, so a MAC moved out of the IP box never races a second update */
const emit = defineEmits<{ change: [value: { ips: string[], macs: string[] }] }>()
const ips = computed(() => props.ips)
const macs = computed(() => props.macs)

const errors = ref<string[]>([])
const SEP = [',', '，', ' ', ';', '；', '、']

function onIps(v: unknown) {
  const r = parseIdentifiers((v as string[]) ?? [])
  errors.value = r.errors
  emit('change', { ips: r.ips, macs: [...new Set([...props.macs, ...r.macs])] })
}
function onMacs(v: unknown) {
  const r = parseIdentifiers((v as string[]) ?? [])
  errors.value = r.errors
  emit('change', { ips: [...new Set([...props.ips, ...r.ips])], macs: r.macs })
}
const empty = computed(() => ips.value.length + macs.value.length === 0)
</script>

<template>
  <div class="grid gap-3" :class="compact ? '' : 'sm:grid-cols-2'">
    <div class="min-w-0">
      <div class="text-body-sm mb-1">
        <span v-if="required" class="color-ant-error mr-0.5">*</span>IP 地址
        <span class="color-ant-text-tertiary text-caption">（推荐）</span>
      </div>
      <a-select
        :value="ips"
        mode="tags"
        :open="false"
        :token-separators="SEP"
        class="w-full mono"
        placeholder="例如 192.168.1.23，回车添加"
        aria-label="IP 地址"
        @update:value="onIps"
      />
      <div class="text-caption color-ant-text-tertiary mt-1 leading-snug">
        这台设备在局域网里的 IP；也可以填网段（如 192.168.1.64/28）把一组设备当成一台。
      </div>
    </div>
    <div class="min-w-0">
      <div class="text-body-sm mb-1">
        MAC 地址 <span class="color-ant-text-tertiary text-caption">（可选）</span>
      </div>
      <a-select
        :value="macs"
        mode="tags"
        :open="false"
        :token-separators="SEP"
        class="w-full mono"
        placeholder="例如 3c:22:fb:12:34:56"
        aria-label="MAC 地址"
        @update:value="onMacs"
      />
      <div class="text-caption color-ant-text-tertiary mt-1 leading-snug">
        IP 会变时的备用识别方式。手机请关闭「私有/随机 MAC 地址」。
      </div>
    </div>
    <div v-if="errors.length" class="text-body-sm color-ant-error sm:col-span-2" role="alert">
      <div v-for="e in errors" :key="e">
        {{ e }}
      </div>
    </div>
    <div v-else-if="required && empty" class="text-body-sm color-ant-warning sm:col-span-2">
      至少填写一个 IP 或 MAC 地址，系统才知道哪些流量属于这台设备。
    </div>
  </div>
</template>
