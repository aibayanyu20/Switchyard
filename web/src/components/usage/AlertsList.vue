<script setup lang="ts">
import type { Alert } from '@/api/types'
import { computed, ref } from 'vue'
import { useAlertsStore } from '@/stores/alerts'
import { relativeTime } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { ALERT_KIND_LABEL, alertRef, alertTone } from '@/utils/subscriptions'

/** 提醒: open alerts (流量快用完, 本机/服务器流量额度, 到期, 疑似共享, 采集中断 …) with 标记已处理. */
const props = withDefaults(defineProps<{ limit?: number, compact?: boolean }>(), { limit: 0, compact: false })
const emit = defineEmits<{ open: [ref: { kind: string, id: number }] }>()
const store = useAlertsStore()
const busy = ref(new Set<number>())
const shown = computed(() => (props.limit ? store.open.slice(0, props.limit) : store.open))

async function resolve(a: Alert) {
  busy.value = new Set([...busy.value, a.id])
  try {
    await store.resolve(a.id)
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
      <a-button size="small" :loading="busy.has(a.id)" @click="resolve(a)">
        标记已处理
      </a-button>
    </li>
  </ul>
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
