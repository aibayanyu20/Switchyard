<script setup lang="ts">
import { computed, useId } from 'vue'
import { natPortsTextProblem, natUsable, parseNatPorts } from '@/utils/natPorts'

/**
 * NAT 机器 (v0.21): 「只有部分端口能用」 switch + the forwarded ports as text
 * (30001-30010, 30001:443 = 外网:内网). Used by the add wizards and the server page.
 */
const nat = defineModel<boolean>('nat', { required: true })
const text = defineModel<string>('text', { required: true })
const props = withDefaults(defineProps<{ sshPort: number, disabled?: boolean, /** show problems of an empty field too */ touched?: boolean }>(), { disabled: false, touched: false })

const id = useId()
const parsed = computed(() => parseNatPorts(text.value))
const problem = computed(() => (nat.value && (text.value.trim() || props.touched) ? natPortsTextProblem(text.value, props.sshPort) : ''))
const usable = computed(() => parsed.value.ports.filter(p => natUsable(p, props.sshPort)).length)
const summary = computed(() => {
  const n = parsed.value.ports.length
  return n ? `共 ${n} 个端口，${usable.value} 个可以用${usable.value < n ? '（SSH 端口除外）' : ''}` : ''
})
</script>

<template>
  <div class="sy-nat">
    <div class="sy-row items-start gap-3">
      <a-switch v-model:checked="nat" :disabled="disabled" :aria-labelledby="`${id}-t`" />
      <div class="min-w-0">
        <div :id="`${id}-t`" class="text-body font-500">
          这是 NAT 机器（只有几个端口能用）
        </div>
        <div class="text-caption text-sy-muted">
          服务商只给了一个域名（或共享 IP）和几个端口时打开
        </div>
      </div>
    </div>
    <div v-if="nat" class="grid gap-1.5">
      <label :for="`${id}-p`" class="text-body-sm font-500">可用端口</label>
      <a-textarea
        :id="`${id}-p`"
        v-model:value="text"
        :auto-size="{ minRows: 2, maxRows: 6 }"
        :disabled="disabled"
        :status="problem ? 'error' : undefined"
        class="mono"
        spellcheck="false"
        placeholder="30001-30010"
      />
      <span v-if="problem" role="alert" class="text-caption text-sy-bad nat-problem">{{ problem }}</span>
      <span v-else-if="summary" class="text-caption text-sy-ok">{{ summary }}</span>
      <span class="text-caption text-sy-muted">
        外网和内网端口一样：写 <span class="mono">30001-30010</span>。不一样：写「外网:内网」，例如 <span class="mono">30001:443</span>。多个用逗号或换行隔开。
      </span>
    </div>
  </div>
</template>

<style scoped>
.sy-nat {
  display: grid;
  gap: 12px;
  padding: 12px 14px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
</style>
