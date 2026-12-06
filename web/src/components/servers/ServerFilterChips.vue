<script setup lang="ts">
import type { Component } from 'vue'
import type { ChipKey } from '@/utils/probeDashboard'
import { CalendarOutlined, CloudUploadOutlined, DisconnectOutlined, FireOutlined, PieChartOutlined, StarOutlined, WarningOutlined } from '@antdv-next/icons'
import { computed } from 'vue'

/**
 * v0.31 counted filter chips under the 我的服务器 toolbar (one at a time; clicking the active one
 * clears it). Counts come from the role-filtered + searched list, so a count is what clicking shows.
 */
const props = defineProps<{ counts: Record<ChipKey, number> }>()
const active = defineModel<ChipKey | null>({ default: null })

const CHIPS: { key: ChipKey, label: string, icon: Component, tip: string, optional?: boolean }[] = [
  { key: 'fav', label: '收藏', icon: StarOutlined, tip: '点卡片上的星标收藏（只存在这个浏览器里）' },
  { key: 'offline', label: '离线', icon: DisconnectOutlined, tip: '实时状态连不上，或者从家里连不上这台服务器' },
  { key: 'load', label: '高负载', icon: FireOutlined, tip: 'CPU 不低于 80%，或内存、硬盘不低于 90%' },
  { key: 'expiring', label: '即将到期', icon: CalendarOutlined, tip: '30 天内到期或已经过期（按「购买与到期」里填的日期）' },
  { key: 'quota', label: '流量快满', icon: PieChartOutlined, tip: '本期流量用了套餐的 80% 以上' },
  { key: 'problem', label: '有问题', icon: WarningOutlined, tip: '部署失败或连不上', optional: true },
  { key: 'new', label: '未部署', icon: CloudUploadOutlined, tip: '还没部署，或有改动还没部署', optional: true },
]

const shown = computed(() => CHIPS.filter(c => !c.optional || props.counts[c.key] > 0 || active.value === c.key))

function toggle(k: ChipKey) {
  active.value = active.value === k ? null : k
}
</script>

<template>
  <div class="sy-fc" role="group" aria-label="筛选服务器">
    <a-tooltip v-for="c in shown" :key="c.key" :title="c.tip" :mouse-enter-delay="0.5">
      <button
        type="button"
        class="sy-fc-chip"
        :class="{ 'sy-fc-on': active === c.key, 'sy-fc-zero': !counts[c.key] }"
        :aria-pressed="active === c.key"
        @click="toggle(c.key)"
      >
        <component :is="c.icon" class="sy-fc-icon" aria-hidden="true" />
        <span>{{ c.label }}</span>
        <span class="sy-fc-n">{{ counts[c.key] }}</span>
      </button>
    </a-tooltip>
  </div>
</template>

<style scoped>
/* one line at every width (it never wraps a lone chip onto a second line): it scrolls sideways,
   the right edge fades out so a cut-off chip reads as 「more this way」 */
.sy-fc {
  display: flex;
  flex-wrap: nowrap;
  gap: 8px;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
  /* 2px of room for the focus ring, taken back by the margin: the row is the chips' 26px */
  margin: -2px;
  padding: 2px 24px 2px 2px;
  mask-image: linear-gradient(to right, black calc(100% - 24px), transparent);
}
.sy-fc::-webkit-scrollbar { display: none; }
.sy-fc-chip {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 26px;
  padding: 0 4px 0 10px;
  border: 1px solid var(--sy-line);
  border-radius: 13px;
  background: var(--sy-surface);
  color: var(--sy-muted);
  font: inherit;
  font-size: 13px;
  line-height: 20px;
  white-space: nowrap;
  cursor: pointer;
  transition: border-color .15s, background-color .15s, color .15s;
}
.sy-fc-chip:hover { border-color: var(--sy-line-strong); color: var(--sy-fg); }
.sy-fc-icon { font-size: 14px; }
.sy-fc-n {
  /* the body font (no slashed 0), figures of equal width */
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 12px;
  line-height: 18px;
  text-align: center;
  font-variant-numeric: tabular-nums;
}
.sy-fc-zero .sy-fc-n { color: var(--sy-faint); }
.sy-fc-on,
.sy-fc-on:hover {
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  border-color: var(--sy-accent);
}
.sy-fc-on .sy-fc-n {
  background: var(--sy-accent);
  color: var(--sy-on-accent);
}
</style>
