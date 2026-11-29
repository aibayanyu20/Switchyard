<script setup lang="ts">
import { ReloadOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount } from 'vue'
import ApplyResultInline from '@/components/ui/ApplyResultInline.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import StatusBadge from '@/components/ui/StatusBadge.vue'
import { useApplyStore } from '@/stores/apply'
import { useStatusStore } from '@/stores/status'
import { formatTime } from '@/utils/format'
import { applyTone } from '@/utils/status'

/** 运行状态: sing-box process, version, last config (ported from overview/SingboxCard). */
const statusStore = useStatusStore()
const applyStore = useApplyStore()
const stop = statusStore.poll(15_000)
onBeforeUnmount(stop)

const st = computed(() => statusStore.status)
const sb = computed(() => st.value?.singbox ?? null)
const runState = computed(() => {
  if (!sb.value)
    return { tone: 'neutral' as const, label: '状态未知' }
  if (!sb.value.available)
    return { tone: 'warn' as const, label: '没有找到 sing-box' }
  return sb.value.running ? { tone: 'ok' as const, label: '运行中' } : { tone: 'bad' as const, label: '没在运行' }
})
const lv = computed(() => st.value?.lastVersion ?? null)
const lvTone = computed(() => applyTone(lv.value))
const lvFailed = computed(() => !!lv.value && lv.value.status !== 'applied' && lv.value.status !== 'skipped')

async function reapply() {
  try {
    await applyStore.reapply()
  }
  catch {}
  void statusStore.load()
}
</script>

<template>
  <SectionCard title="代理服务" :loading="statusStore.loading && !st">
    <template #extra>
      <a-button :loading="applyStore.reapplying" @click="reapply">
        <template #icon>
          <ReloadOutlined />
        </template>
        重新应用配置
      </a-button>
    </template>
    <dl class="sy-rt">
      <div>
        <dt>状态</dt>
        <dd><StatusBadge :tone="runState.tone" :label="runState.label" variant="dot" :pulse="runState.tone === 'ok'" /></dd>
      </div>
      <div>
        <dt>Switchyard 版本</dt>
        <dd class="mono">
          {{ st?.version || '—' }}
        </dd>
      </div>
      <div>
        <dt>sing-box 版本</dt>
        <dd class="mono">
          {{ sb?.version || '—' }}
        </dd>
      </div>
      <div>
        <dt>PID</dt>
        <dd class="mono">
          {{ sb?.running ? sb.pid : '—' }}
        </dd>
      </div>
      <div>
        <dt>启动于</dt>
        <dd class="mono">
          {{ sb?.running ? formatTime(sb.startedAt) : '—' }}
        </dd>
      </div>
      <div>
        <dt>最近一次配置</dt>
        <dd>
          <span v-if="lv" class="sy-row flex-wrap">
            <span class="mono">#{{ lv.id }}</span>
            <StatusBadge :tone="lvTone.tone" :label="lvTone.label" />
            <span class="text-caption sy-faint">{{ formatTime(lv.createdAt) }}</span>
          </span>
          <span v-else class="sy-faint">还没有生成</span>
        </dd>
      </div>
    </dl>
    <ApplyResultInline v-if="lvFailed && lv" class="mt-4" :version="lv" :busy="applyStore.reapplying" @retry="reapply" />
    <ApplyResultInline v-else-if="sb?.lastError" class="mt-4" :version="{ status: 'start_failed', error: sb.lastError }" :busy="applyStore.reapplying" @retry="reapply" />
  </SectionCard>
</template>

<style scoped>
.sy-rt {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 16px 24px;
  margin: 0;
}
.sy-rt dt {
  margin-bottom: 4px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-rt dd {
  margin: 0;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--sy-fg);
}
.sy-faint {
  color: var(--sy-faint);
}
</style>
