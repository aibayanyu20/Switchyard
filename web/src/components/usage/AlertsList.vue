<script setup lang="ts">
import type { Alert } from '@/api/types'
import { DownOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { useAlertsStore } from '@/stores/alerts'
import { relativeTime } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { ALERT_KIND_LABEL, ALERT_QUIET_DEFAULT_HOURS, ALERT_QUIET_OPTIONS, alertQuietText, alertRef, alertResolvedText, alertTone } from '@/utils/subscriptions'

/**
 * 提醒: open alerts (流量快用完, 本机/服务器流量额度, 到期, 疑似共享, 采集中断 …) with 标记已处理.
 * v0.36: 标记已处理 keeps the same reminder quiet for 24 小时 (▾: 7 / 30 天) — the checks used to
 * bring it straight back at their next run.
 */
const props = withDefaults(defineProps<{ limit?: number, compact?: boolean }>(), { limit: 0, compact: false })
const emit = defineEmits<{ open: [ref: { kind: string, id: number }] }>()
const store = useAlertsStore()
const busy = ref(new Set<number>())
const shown = computed(() => (props.limit ? store.open.slice(0, props.limit) : store.open))

const quietDefault = alertQuietText(ALERT_QUIET_DEFAULT_HOURS)
const quietMenu = ALERT_QUIET_OPTIONS.filter(o => o.hours !== ALERT_QUIET_DEFAULT_HOURS)
  .map(o => ({ key: String(o.hours), label: o.label }))

async function resolve(a: Alert, hours = ALERT_QUIET_DEFAULT_HOURS) {
  busy.value = new Set([...busy.value, a.id])
  try {
    await store.resolve(a.id, hours)
    feedback.message.success(alertResolvedText(hours, a.level))
  }
  catch {}
  finally {
    const s = new Set(busy.value)
    s.delete(a.id)
    busy.value = s
  }
}
function target(a: Alert) {
  const r = alertRef(a.ref)
  return r.kind ? r : null
}
</script>

<template>
  <div v-if="!shown.length" class="text-body-sm text-sy-muted">
    没有要处理的提醒
  </div>
  <ul v-else class="sy-al">
    <li v-for="a in shown" :key="a.id" class="sy-al-row" :class="`sy-tone-${alertTone(a.level)}`">
      <span class="sy-al-bar" aria-hidden="true" />
      <div class="min-w-0 flex-1">
        <div class="flex flex-wrap items-center gap-x-2 text-body-sm">
          <span class="font-500 sy-al-kind">{{ ALERT_KIND_LABEL[a.kind] ?? a.kind }}</span>
          <span v-if="a.level === 'crit'" class="sy-al-crit">严重</span>
          <span class="sy-break">{{ a.message }}</span>
        </div>
        <div class="text-caption text-sy-faint" :title="formatTime(a.updatedAt)">
          {{ relativeTime(a.updatedAt) }}
        </div>
      </div>
      <a-button v-if="!compact && target(a)" type="link" size="small" class="px-0!" @click="emit('open', target(a)!)">
        查看
      </a-button>
      <a-space-compact size="small">
        <a-button size="small" :loading="busy.has(a.id)" :title="`${quietDefault}内不再提醒这一条`" @click="resolve(a)">
          标记已处理
        </a-button>
        <a-dropdown
          :menu="{ items: quietMenu, onClick: ({ key }: { key: string | number }) => resolve(a, Number(key)) }"
          :trigger="['click']"
          :disabled="busy.has(a.id)"
          placement="bottomRight"
        >
          <a-button size="small" aria-label="更久不再提醒" title="更久不再提醒">
            <template #icon>
              <DownOutlined />
            </template>
          </a-button>
        </a-dropdown>
      </a-space-compact>
    </li>
  </ul>
  <p v-if="shown.length && !compact" class="m-0 mt-2 text-caption text-sy-faint">
    标记已处理后，同一条提醒 {{ quietDefault }}内不会再出现（点 ▾ 可选 7 天或 30 天）；情况变严重时仍会马上提醒。
  </p>
</template>

<style scoped>
.sy-al { margin: 0; padding: 0; list-style: none; display: grid; gap: 6px; }
.sy-al-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 10px;
  padding: 8px 10px;
  border-radius: var(--sy-radius-md);
  background: var(--tone-soft);
}
.sy-al-bar { align-self: stretch; width: 3px; border-radius: 2px; background: var(--tone); }
.sy-al-kind { color: var(--tone); }
.sy-al-crit {
  padding: 0 6px;
  border-radius: 4px;
  background: var(--tone);
  color: var(--sy-surface);
  font-size: 11px;
  line-height: 18px;
}
</style>
