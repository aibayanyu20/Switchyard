<script setup lang="ts">
import type { ApplyResult, ConfigVersion } from '@/api/types'
import type { ApplyAction } from '@/utils/applyErrors'
import { CheckCircleFilled, LoadingOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { APPLY_ACTION_LABELS, APPLY_ACTION_ROUTES, HELD_TITLE, LOGS_COMMAND, mapApplyError } from '@/utils/applyErrors'
import CodeBlock from './CodeBlock.vue'

/**
 * Inline outcome of a config apply (wizards, forms): green 「配置已生效」, or the mapped error
 * with its fix actions and a collapsed 「技术细节」. retry / proxyAll are emitted to the caller;
 * mirror / port navigate; logs reveals the journalctl command. Renders nothing without input.
 */
const props = defineProps<{
  result?: ApplyResult | null
  version?: Pick<ConfigVersion, 'status' | 'error' | 'held'> | null
  busy?: boolean
}>()
const emit = defineEmits<{ retry: [], proxyAll: [] }>()
const router = useRouter()
const showLogs = ref(false)

type View
  = | { kind: 'busy' }
    | { kind: 'ok' }
    | { kind: 'warn', title: string, detail: string }
    | { kind: 'error', title: string, raw: string, actions: ApplyAction[] }
    | null

const view = computed<View>(() => {
  if (props.busy)
    return { kind: 'busy' }
  const r = props.result
  const status = r?.status ?? props.version?.status
  const error = r?.error ?? props.version?.error ?? ''
  if (!status)
    return null
  if (status === 'skipped')
    return { kind: 'warn', title: '配置已保存，但代理服务没在运行', detail: error }
  if ((r ?? props.version)?.held)
    return { kind: 'warn', title: HELD_TITLE, detail: error }
  if (status !== 'applied' || (r && !r.ok)) {
    const m = mapApplyError(error)
    return { kind: 'error', title: m.title, raw: m.raw, actions: m.actions }
  }
  if (r?.gateway?.requested && !r.gateway.active)
    return { kind: 'warn', title: '配置已生效，但旁路由还没生效', detail: r.gateway.error }
  return { kind: 'ok' }
})

function run(a: ApplyAction) {
  const to = APPLY_ACTION_ROUTES[a]
  if (to)
    void router.push(to)
  else if (a === 'retry')
    emit('retry')
  else if (a === 'proxyAll')
    emit('proxyAll')
  else if (a === 'logs')
    showLogs.value = !showLogs.value
}
</script>

<template>
  <div v-if="view" class="sy-ari" role="status" aria-live="polite">
    <div v-if="view.kind === 'busy'" class="sy-ari-line">
      <LoadingOutlined class="sy-ari-busy" />
      <span>正在应用配置…</span>
    </div>
    <div v-else-if="view.kind === 'ok'" class="sy-ari-line sy-ari-ok">
      <CheckCircleFilled />
      <span class="font-500">配置已生效</span>
    </div>
    <a-alert v-else-if="view.kind === 'warn'" type="warning" show-icon :title="view.title" :description="view.detail || undefined" />
    <a-alert v-else type="error" show-icon>
      <template #title>
        <span class="font-500">{{ view.title }}</span>
      </template>
      <template #description>
        <div class="sy-ari-actions">
          <a-button
            v-for="(a, i) in view.actions"
            :key="a"
            size="small"
            :type="i === 0 ? 'primary' : 'default'"
            @click="run(a)"
          >
            {{ APPLY_ACTION_LABELS[a] }}
          </a-button>
        </div>
        <CodeBlock v-if="showLogs" class="mt-2" inline :code="LOGS_COMMAND" what="命令" />
        <details v-if="view.raw" class="sy-ari-raw">
          <summary class="text-caption">
            技术细节
          </summary>
          <CodeBlock inline :code="view.raw" what="错误信息" aria-label="错误详情" />
        </details>
      </template>
    </a-alert>
  </div>
</template>

<style scoped>
.sy-ari {
  min-width: 0;
}
.sy-ari-line {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--sy-muted);
}
.sy-ari-ok {
  padding: 8px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
}
.sy-ari-busy {
  color: var(--sy-accent);
}
.sy-ari-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-top: 4px;
}
.sy-ari-raw {
  margin-top: 8px;
}
.sy-ari-raw summary {
  cursor: pointer;
  color: var(--sy-muted);
  margin-bottom: 6px;
}
</style>
