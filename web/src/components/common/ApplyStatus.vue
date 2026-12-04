<script setup lang="ts">
import type { HealthActionKey } from '@/utils/health'
import { CloseCircleFilled, ExclamationCircleFilled } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { useRoute } from 'vue-router'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import { useHealth } from '@/composables/useHealth'
import { useApplyStore } from '@/stores/apply'
import { useStatusStore } from '@/stores/status'
import { LOGS_COMMAND } from '@/utils/applyErrors'

/**
 * Strip at the top of the content column while the latest apply failed / sing-box is down /
 * 旁路由 is not active. Driven by useHealth + status.lastVersion, so it survives reloads; not
 * dismissible. Hidden on 首页 (HealthHero covers it). Sits above modal masks (z 1001).
 */
const route = useRoute()
const { issues, busy, run } = useHealth()
const statusStore = useStatusStore()
const applyStore = useApplyStore()
const detailOpen = ref(false)

const issue = computed(() => issues.value.find(i => i.id === 'singbox' || i.id === 'apply') ?? issues.value.find(i => i.id === 'gateway'))
const visible = computed(() => !!issue.value && route.name !== 'overview')
const actions = computed(() => (issue.value?.actions ?? []).filter(a => a.key !== 'proxyAll' && a.key !== 'logs'))
const rawError = computed(() => {
  const i = issue.value
  if (!i || (i.id === 'apply' && i.level === 'warn')) // held: the detail says it all
    return ''
  if (i.id === 'apply')
    return applyStore.last && (!statusStore.lastVersion || applyStore.last.versionId >= statusStore.lastVersion.id) ? applyStore.last.error : (statusStore.lastVersion?.error ?? '')
  if (i.id === 'singbox')
    return statusStore.status?.singbox.lastError || i.detail || ''
  return i.detail ?? ''
})

async function onAction(key: HealthActionKey) {
  detailOpen.value = false
  await run(key)
}
</script>

<template>
  <div v-if="visible && issue" class="sy-as sy-above-modal" :class="issue.level === 'bad' ? 'sy-tone-bad' : 'sy-tone-warn'" role="alert">
    <component :is="issue.level === 'bad' ? CloseCircleFilled : ExclamationCircleFilled" class="sy-as-icon" aria-hidden="true" />
    <span class="sy-as-title">{{ issue.title }}</span>
    <span class="sy-as-actions">
      <a-button
        v-for="(a, i) in actions"
        :key="a.key"
        size="small"
        :type="i === 0 ? 'primary' : 'default'"
        :danger="i === 0 && issue.level === 'bad'"
        :loading="busy === a.key"
        @click="onAction(a.key)"
      >
        {{ a.label }}
      </a-button>
      <a-button size="small" type="text" @click="detailOpen = true">详情</a-button>
    </span>
    <a-modal v-model:open="detailOpen" :title="issue.title" :footer="null" :width="640" centered>
      <div class="flex flex-col gap-3">
        <p v-if="issue.detail" class="m-0 text-body color-[var(--sy-muted)]">
          {{ issue.detail }}
        </p>
        <div v-if="rawError">
          <div class="text-caption mb-1 color-[var(--sy-faint)]">
            技术细节
          </div>
          <CodeBlock inline :code="rawError" what="错误信息" aria-label="错误详情" />
        </div>
        <div>
          <div class="text-caption mb-1 color-[var(--sy-faint)]">
            查看日志命令
          </div>
          <CodeBlock inline :code="LOGS_COMMAND" what="命令" />
        </div>
      </div>
    </a-modal>
  </div>
</template>

<style scoped>
.sy-as {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  padding: 10px 16px;
  background: var(--tone-soft);
  border-bottom: 1px solid var(--sy-line);
  color: var(--sy-fg);
}
@media (min-width: 768px) {
  .sy-as { padding-inline: 24px; }
}
.sy-as-icon {
  color: var(--tone);
  font-size: 16px;
}
.sy-as-title {
  flex: 1 1 200px;
  min-width: 0;
  font-weight: 500;
  overflow-wrap: anywhere;
}
.sy-as-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
</style>
