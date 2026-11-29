<script setup lang="ts">
import type { RelayJob, RelayJobStep } from '@/api/types'
import { CheckCircleFilled, ClockCircleOutlined, CloseCircleFilled, ExclamationCircleFilled, LoadingOutlined, MinusCircleOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { formatBytes } from '@/utils/gateway'
import { jobProgress, stepStatusIcon } from '@/utils/relay'

/** Live step list of a relay job (deploy / uninstall / suggest). The parent owns polling. */
const props = withDefaults(defineProps<{
  job: RelayJob | null
  expired?: boolean
  /** show the 取消 button while running */
  cancelable?: boolean
  canceling?: boolean
  compact?: boolean
}>(), { expired: false, cancelable: true, canceling: false, compact: false })
const emit = defineEmits<{ cancel: [] }>()

const ICONS = {
  clock: ClockCircleOutlined,
  loading: LoadingOutlined,
  check: CheckCircleFilled,
  warning: ExclamationCircleFilled,
  close: CloseCircleFilled,
  minus: MinusCircleOutlined,
} as const

const percent = computed(() => jobProgress(props.job))
const running = computed(() => props.job?.status === 'running')

function stepPercent(s: RelayJobStep): number {
  return s.progress && s.progress.total > 0 ? Math.min(100, Math.round((s.progress.done / s.progress.total) * 100)) : 0
}
function showLog(s: RelayJobStep): boolean {
  return !!s.log && (s.status === 'failed' || s.status === 'warn')
}
function duration(s: RelayJobStep): string {
  if (!s.durationMs || s.status === 'pending' || s.status === 'running')
    return ''
  return s.durationMs < 1000 ? `${s.durationMs} ms` : `${(s.durationMs / 1000).toFixed(1)} s`
}
</script>

<template>
  <div class="grid gap-3">
    <a-alert v-if="expired" type="info" show-icon title="任务记录已过期（面板只保留最近 1 小时的任务），请刷新查看中转机状态。" />
    <template v-else-if="job">
      <div v-if="!compact" class="flex items-center gap-3">
        <a-progress :percent="percent" :status="job.status === 'failed' ? 'exception' : job.status === 'succeeded' ? 'success' : job.status === 'canceled' ? 'normal' : 'active'" size="small" class="flex-1 m-0!" />
        <a-button v-if="cancelable && running" size="small" :loading="canceling" @click="emit('cancel')">
          取消
        </a-button>
      </div>
      <ol class="sy-steps" :class="{ 'sy-steps-compact': compact }">
        <li v-for="s in job.steps" :key="s.id" class="sy-step" :class="`sy-step-${s.status}`">
          <component :is="ICONS[stepStatusIcon(s.status).icon]" class="sy-step-icon" :aria-label="stepStatusIcon(s.status).label" />
          <div class="min-w-0 flex-1">
            <div class="flex items-baseline gap-2">
              <span class="sy-step-title">{{ s.title }}</span>
              <span v-if="duration(s)" class="text-caption color-ant-text-tertiary mono">{{ duration(s) }}</span>
            </div>
            <div v-if="s.message" class="sy-step-msg">
              {{ s.message }}
            </div>
            <div v-if="s.status === 'running' && s.progress && s.progress.total > 0" class="flex items-center gap-2 mt-1">
              <a-progress :percent="stepPercent(s)" size="small" class="flex-1 m-0!" />
              <span class="text-caption color-ant-text-tertiary mono shrink-0">{{ formatBytes(s.progress.done) }} / {{ formatBytes(s.progress.total) }}</span>
            </div>
            <a-collapse v-if="showLog(s) && !compact" ghost size="small" class="sy-step-log" :items="[{ key: 'log', label: '查看日志' }]">
              <template #contentRender>
                <MonacoEditor :model-value="s.log" read-only language="plaintext" :auto-height="{ minLines: 3, maxLines: 16 }" word-wrap aria-label="步骤日志" />
              </template>
            </a-collapse>
          </div>
        </li>
      </ol>
      <div v-if="compact && cancelable && running" class="flex justify-end">
        <a-button size="small" :loading="canceling" @click="emit('cancel')">
          取消
        </a-button>
      </div>
    </template>
    <a-skeleton v-else active :paragraph="{ rows: 4 }" />
  </div>
</template>

<style scoped>
.sy-steps {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 10px;
}
.sy-steps-compact { gap: 4px; }
.sy-step {
  display: flex;
  gap: 10px;
  align-items: flex-start;
  min-width: 0;
}
.sy-step-icon {
  margin-top: 3px;
  font-size: 15px;
  color: var(--sy-faint);
}
.sy-step-running .sy-step-icon { color: var(--sy-accent); }
.sy-step-done .sy-step-icon { color: var(--sy-ok); }
.sy-step-warn .sy-step-icon { color: var(--sy-warn); }
.sy-step-failed .sy-step-icon { color: var(--sy-bad); }
.sy-step-title {
  font-size: 14px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-step-pending .sy-step-title,
.sy-step-skipped .sy-step-title { color: var(--sy-muted); }
.sy-step-msg {
  font-size: 13px;
  color: var(--sy-muted);
  word-break: break-word;
}
.sy-step-failed .sy-step-msg { color: var(--sy-bad); }
.sy-step-warn .sy-step-msg { color: var(--sy-warn); }
.sy-steps-compact .sy-step-title { font-size: 13px; }
.sy-steps-compact .sy-step-msg { font-size: 12px; }
.sy-step-log :deep(.ant-collapse-header) { padding-left: 0 !important; }
</style>
