<script setup lang="ts">
import type { HealthActionKey } from '@/utils/health'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, MinusCircleOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import { useHealth } from '@/composables/useHealth'
import { LOGS_COMMAND } from '@/utils/applyErrors'

/** 首页 top: one big sentence about the whole system, then up to 3 issues with their fixes. */
const props = defineProps<{
  /** enabled devices currently in use */
  inUse: number
  nodesOk: number
  nodesTotal: number
  /** enabled nodes never speed-tested */
  nodesUntested?: number
}>()

const { health, busy, run } = useHealth()
const showLogs = ref(false)

// "ok" only means the service is fine: with no node, or none tested yet, nothing is
// known to work, so stay neutral instead of showing a green 「一切正常」.
const nodesUnknown = computed(() => props.nodesTotal === 0 || (props.nodesOk === 0 && (props.nodesUntested ?? 0) > 0))
const tone = computed(() => health.value.level === 'ok' && nodesUnknown.value
  ? 'neutral'
  : ({ ok: 'ok', warn: 'warn', bad: 'bad', unknown: 'neutral' } as const)[health.value.level])
const icon = computed(() => ({ ok: CheckCircleFilled, warn: ExclamationCircleFilled, bad: CloseCircleFilled, neutral: MinusCircleOutlined })[tone.value])
const sentence = computed(() => {
  const h = health.value
  if (h.level === 'ok') {
    if (!props.nodesTotal)
      return '服务已就绪 · 还没有节点'
    if (nodesUnknown.value)
      return `服务已就绪 · ${props.nodesUntested} 个节点还没测速`
    return `一切正常 · ${props.inUse} 台设备在用，节点 ${props.nodesOk}/${props.nodesTotal} 可用`
  }
  if (h.level === 'unknown')
    return '状态未知'
  return h.title
})
const issues = computed(() => health.value.issues.slice(0, 3))
const multiple = computed(() => health.value.issues.length > 1)

async function onAction(key: HealthActionKey) {
  if (key === 'logs') {
    showLogs.value = !showLogs.value
    return
  }
  await run(key)
}
</script>

<template>
  <section class="sy-hh" :class="`sy-tone-${tone}`" aria-live="polite">
    <div class="sy-hh-main">
      <span class="sy-hh-icon" aria-hidden="true">
        <component :is="icon" />
      </span>
      <div class="min-w-0 flex-1">
        <h2 class="text-display sy-hh-title">
          {{ sentence }}
        </h2>
        <RouterLink :to="{ path: '/system', query: { tab: 'status' } }" class="text-body-sm sy-hh-link">
          运行详情
        </RouterLink>
      </div>
    </div>

    <ul v-if="issues.length && (multiple || issues[0]!.actions.length || issues[0]!.detail)" class="sy-hh-issues">
      <li v-for="it in issues" :key="it.id" class="sy-hh-issue">
        <div v-if="multiple || it.detail" class="sy-hh-text">
          <div v-if="multiple" class="text-body font-500">
            {{ it.title }}
          </div>
          <div v-if="it.detail" class="text-body-sm sy-hh-detail sy-break">
            {{ it.detail }}
          </div>
        </div>
        <div v-if="it.actions.length" class="sy-hh-actions">
          <a-button
            v-for="(a, i) in it.actions"
            :key="a.key"
            :type="i === 0 ? 'primary' : 'default'"
            :loading="busy === a.key"
            @click="onAction(a.key)"
          >
            {{ a.label }}
          </a-button>
        </div>
      </li>
    </ul>
    <CodeBlock v-if="showLogs" class="mt-3" inline :code="LOGS_COMMAND" what="命令" />
  </section>
</template>

<style scoped>
.sy-hh {
  padding: 20px;
  border-radius: var(--sy-radius-lg);
  border: 1px solid var(--sy-line);
  background: var(--sy-surface);
}
.sy-tone-bad.sy-hh,
.sy-tone-warn.sy-hh {
  border-color: color-mix(in srgb, var(--tone) 30%, var(--sy-line));
  background: var(--tone-soft);
}
.sy-hh-main {
  display: flex;
  align-items: flex-start;
  gap: 16px;
}
.sy-hh-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 44px;
  height: 44px;
  border-radius: 999px;
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 24px;
}
.sy-tone-bad .sy-hh-icon,
.sy-tone-warn .sy-hh-icon {
  background: var(--sy-surface);
}
.sy-tone-neutral .sy-hh-icon {
  background: var(--sy-sunken);
  color: var(--sy-faint);
}
.sy-hh-title {
  margin: 0;
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-hh-link {
  display: inline-block;
  margin-top: 4px;
  color: var(--sy-muted);
}
.sy-hh-link:hover {
  color: var(--sy-accent);
}
.sy-hh-issues {
  margin: 16px 0 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}
.sy-hh-issue {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 16px;
  padding: 12px 16px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
/* wrap the buttons under the text instead of squeezing it on phones */
.sy-hh-text {
  flex: 1 1 240px;
  min-width: 0;
}
.sy-hh-detail {
  color: var(--sy-muted);
}
.sy-hh-actions {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}
@media (max-width: 767px) {
  .sy-hh { padding: 16px; }
  .sy-hh-title { font-size: 22px; line-height: 30px; }
  .sy-hh-icon { width: 36px; height: 36px; font-size: 20px; }
}
</style>
