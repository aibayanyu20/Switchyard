<script setup lang="ts">
import type { GatewayPreflight } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, ReloadOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import ConnectSnippet from '@/components/device/ConnectSnippet.vue'
import { formatTime } from '@/utils/format'
import { sortPreflight, splitFix } from '@/utils/gateway'

/** 主机检查: every host prerequisite for 旁路由 with a Chinese fix hint (and copyable commands). */
const props = withDefaults(defineProps<{ preflight: GatewayPreflight | null, checking?: boolean, bordered?: boolean }>(), { checking: false, bordered: false })
const emit = defineEmits<{ recheck: [] }>()

const checks = computed(() => sortPreflight(props.preflight?.checks ?? []).map(c => ({ ...c, fixParts: splitFix(c.fix || '') })))
const counts = computed(() => {
  const cs = props.preflight?.checks ?? []
  return { fail: cs.filter(c => c.status === 'fail').length, warn: cs.filter(c => c.status === 'warn').length }
})
</script>

<template>
  <a-card :variant="bordered ? 'outlined' : 'borderless'">
    <template #title>
      <div class="flex items-center gap-2 flex-wrap">
        <span>主机检查</span>
        <a-tag v-if="preflight && preflight.ok && !counts.warn" color="success" :bordered="false" class="m-0!">
          全部通过
        </a-tag>
        <a-tag v-else-if="preflight && preflight.ok" color="warning" :bordered="false" class="m-0!">
          可以使用 · {{ counts.warn }} 项提醒
        </a-tag>
        <a-tag v-else-if="preflight" color="error" :bordered="false" class="m-0!">
          {{ counts.fail }} 项未通过
        </a-tag>
      </div>
    </template>
    <template #extra>
      <a-button size="small" type="text" :loading="checking" @click="emit('recheck')">
        <template #icon>
          <ReloadOutlined />
        </template>
        重新检查
      </a-button>
    </template>
    <a-skeleton v-if="!preflight" active :paragraph="{ rows: 4 }" />
    <template v-else>
      <div class="text-[12.5px] color-ant-text-tertiary mb-2 leading-relaxed">
        旁路由需要服务器本身支持（Linux、管理员权限、IP 转发等）。红色的必须修复才能开启；黄色的是提醒，不影响使用。修改后点「重新检查」。
      </div>
      <ul class="sy-pf">
        <li v-for="c in checks" :key="c.id" :class="`sy-pf-${c.status}`">
          <CheckCircleFilled v-if="c.status === 'ok'" class="sy-pf-icon" />
          <ExclamationCircleFilled v-else-if="c.status === 'warn'" class="sy-pf-icon" />
          <CloseCircleFilled v-else class="sy-pf-icon" />
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-baseline gap-x-2">
              <span class="font-500">{{ c.title }}</span>
              <span v-if="c.detail" class="text-[12px] color-ant-text-tertiary break-all">{{ c.detail }}</span>
            </div>
            <template v-if="c.status !== 'ok' && c.fix">
              <div v-for="(t, i) in c.fixParts.text" :key="i" class="text-[12.5px] color-ant-text-secondary leading-relaxed mt-0.5">
                {{ t }}
              </div>
              <ConnectSnippet v-if="c.fixParts.code.length" :code="c.fixParts.code.join('\n')" class="mt-1.5" />
            </template>
          </div>
        </li>
      </ul>
      <div class="text-[12px] color-ant-text-quaternary mt-2">
        检查于 {{ formatTime(preflight.checkedAt) }}
      </div>
    </template>
  </a-card>
</template>

<style scoped>
.sy-pf {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 10px;
  font-size: 13px;
}
.sy-pf li {
  display: flex;
  gap: 10px;
  align-items: flex-start;
}
.sy-pf-icon {
  margin-top: 3px;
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
.sy-pf :deep(pre) {
  white-space: pre-wrap;
  word-break: break-all;
}
</style>
