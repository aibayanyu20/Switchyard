<script setup lang="ts">
import type { GatewayPreflight } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, CopyOutlined, ExclamationCircleFilled, ReloadOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useClipboard } from '@/composables/useClipboard'
import { formatTime } from '@/utils/format'
import { sortPreflight, splitFix } from '@/utils/gateway'

/** 主机检查: every host prerequisite for 旁路由 with a Chinese fix hint (and copyable commands). */
const props = withDefaults(defineProps<{
  preflight: GatewayPreflight | null
  checking?: boolean
  /** v0.8: accepted and ignored */
  bordered?: boolean
  /** v0.8: no card chrome */
  plain?: boolean
}>(), { checking: false, bordered: false, plain: false })
const { copy } = useClipboard()
const emit = defineEmits<{ recheck: [] }>()

const checks = computed(() => sortPreflight(props.preflight?.checks ?? []).map(c => ({ ...c, fixParts: splitFix(c.fix || '') })))
const counts = computed(() => {
  const cs = props.preflight?.checks ?? []
  return { fail: cs.filter(c => c.status === 'fail').length, warn: cs.filter(c => c.status === 'warn').length }
})
</script>

<template>
  <SectionCard title="主机检查" description="旁路由需要服务器本身支持：红色的必须处理，黄色的只是提醒" :variant="plain ? 'plain' : 'default'" :loading="checking">
    <template #extra>
      <StatusBadge v-if="preflight && preflight.ok && !counts.warn" tone="ok" label="全部通过" />
      <StatusBadge v-else-if="preflight && preflight.ok" tone="warn" :label="`可以使用 · ${counts.warn} 项提醒`" />
      <StatusBadge v-else-if="preflight" tone="bad" :label="`${counts.fail} 项没通过`" />
    </template>
    <a-skeleton v-if="!preflight" active :paragraph="{ rows: 4 }" />
    <template v-else>
      <ul class="sy-pf">
        <li v-for="c in checks" :key="c.id" :class="`sy-pf-${c.status}`">
          <CheckCircleFilled v-if="c.status === 'ok'" class="sy-pf-icon" />
          <ExclamationCircleFilled v-else-if="c.status === 'warn'" class="sy-pf-icon" />
          <CloseCircleFilled v-else class="sy-pf-icon" />
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-baseline gap-x-2">
              <span class="font-500">{{ c.title }}</span>
              <span v-if="c.detail" class="text-caption color-ant-text-tertiary sy-break">{{ c.detail }}</span>
            </div>
            <template v-if="c.status !== 'ok' && c.fix">
              <div v-for="(t, i) in c.fixParts.text" :key="i" class="text-body-sm color-ant-text-secondary mt-0.5">
                {{ t }}
              </div>
              <template v-if="c.fixParts.code.length">
                <CodeBlock inline :code="c.fixParts.code.join('\n')" what="修复命令" class="mt-2" />
                <a-button size="small" class="mt-2" @click="copy(c.fixParts.code.join('\n'), '修复命令')">
                  <template #icon>
                    <CopyOutlined />
                  </template>
                  复制修复命令
                </a-button>
              </template>
            </template>
          </div>
        </li>
      </ul>
      <div class="sy-pf-foot">
        <a-button :type="preflight.ok ? 'default' : 'primary'" :loading="checking" @click="emit('recheck')">
          <template #icon>
            <ReloadOutlined />
          </template>
          {{ preflight.ok ? '重新检查' : '我已处理，重新检查' }}
        </a-button>
        <span class="text-caption color-ant-text-quaternary">检查于 {{ formatTime(preflight.checkedAt) }}</span>
      </div>
    </template>
  </SectionCard>
</template>

<style scoped>
.sy-pf {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 12px;
}
.sy-pf li {
  display: flex;
  gap: 10px;
  align-items: flex-start;
}
.sy-pf-icon {
  margin-top: 4px;
  flex: none;
}
.sy-pf-ok .sy-pf-icon {
  color: var(--sy-ok);
}
.sy-pf-warn .sy-pf-icon {
  color: var(--sy-warn);
}
.sy-pf-fail .sy-pf-icon {
  color: var(--sy-bad);
}
.sy-pf-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  margin-top: 16px;
}
</style>
