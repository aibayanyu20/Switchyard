<script setup lang="ts">
import type { Component } from 'vue'
import type { ServerLiveStatus, UsageServerRow } from '@/api/types'
import type { BarLevel, ProbeState } from '@/utils/serverStatus'
import { CloseCircleFilled, DashboardOutlined, DatabaseOutlined, ExclamationCircleFilled, HddOutlined, SwapOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { loadParts, loadText, quotaMeter, shortBytes } from '@/utils/probeDashboard'

/**
 * v0.31 服务器实时状态 on a 服务器 card as a 2×2 meter grid: CPU (with load), 内存, 硬盘 and
 * 本期流量 (from the usage row; 开机以来 when the server has no usage row, e.g. relay-only).
 * Each meter: label + percent + thin bar + 「used / total」. Text keeps text colours; a warn / bad
 * level adds an icon, so colour is never the only signal.
 *
 * Fixed layout: the four meters are always there, one line each part. Without live data they show
 * 「—」 on empty tracks and a faint 「—」 caption, so a card without data has the same gaps as one
 * with data (本期流量 still has its numbers: it does not need SSH). Why there is no
 * data (离线, 没存 SSH 凭据…) and 采集失败 are in the card's message icon (ServerAlerts), not here.
 */
const props = defineProps<{
  state: ProbeState
  /** the raw entry (load, bytes) */
  status?: ServerLiveStatus
  /** this server's row of GET /api/usage/servers (absent = relay-only or not loaded) */
  usage?: UsageServerRow
}>()

/** 开机以来 is not 本期流量: say so */
const TOTAL_TIP = '开机以来所有网卡的上传 / 下载总量，服务器重启后从 0 开始；和「本期流量」不是一回事'

interface Meter {
  key: string
  label: string
  icon: Component
  text: string
  pct: number
  level: BarLevel
  caption: string
  /** fill = bar, empty = track only, dashed = no bar at all */
  bar: 'fill' | 'empty' | 'dashed'
  title?: string
  link?: boolean
  /** CPU: the load caption in parts (a narrow meter drops 「负载」 and load5 / load15) */
  load?: { first: string, rest: string }
}

const data = computed(() => (props.state.kind === 'data' ? props.state : null))

const meters = computed<Meter[]>(() => {
  const d = data.value
  const st = props.status
  // no data: the value says 「—」; the caption is drawn as a faint 「—」 (template) so the meter
  // keeps its height and its gaps
  const dash = { text: '—', pct: 0, level: 'ok' as BarLevel, caption: '', bar: 'empty' as const }
  const cpu: Meter = d && st
    ? { key: 'cpu', label: 'CPU', icon: DashboardOutlined, text: d.cpu.text, pct: d.cpu.pct, level: d.cpu.level, caption: `负载 ${loadText(st)}`, bar: 'fill', title: `负载（最近 1 / 5 / 15 分钟的平均值）：${loadText(st)}`, load: loadParts(st) }
    : { key: 'cpu', label: 'CPU', icon: DashboardOutlined, ...dash }
  const mem: Meter = d && st
    ? { key: 'mem', label: '内存', icon: DatabaseOutlined, text: d.mem.text, pct: d.mem.pct, level: d.mem.level, caption: `${shortBytes(st.memUsed)} / ${shortBytes(st.memTotal)}`, bar: 'fill' }
    : { key: 'mem', label: '内存', icon: DatabaseOutlined, ...dash }
  const disk: Meter = d && st
    ? { key: 'disk', label: '硬盘', icon: HddOutlined, text: d.disk.text, pct: d.disk.pct, level: d.disk.level, caption: `${shortBytes(st.diskUsed)} / ${shortBytes(st.diskTotal)}`, bar: 'fill' }
    : { key: 'disk', label: '硬盘', icon: HddOutlined, ...dash }

  let traffic: Meter
  const q = quotaMeter(props.usage)
  if (q) {
    traffic = {
      key: 'quota',
      label: '本期流量',
      icon: SwapOutlined,
      text: q.text,
      pct: q.pct,
      level: q.level,
      caption: q.caption,
      bar: q.kind === 'quota' ? 'fill' : 'empty',
      link: true,
    }
  }
  else {
    traffic = d && st
      ? { key: 'total', label: '开机以来', icon: SwapOutlined, text: shortBytes((st.rxTotal || 0) + (st.txTotal || 0)), pct: 0, level: 'ok', caption: `↑${shortBytes(st.txTotal)} ↓${shortBytes(st.rxTotal)}`, bar: 'dashed', title: TOTAL_TIP }
      : { key: 'total', label: '开机以来', icon: SwapOutlined, text: '—', pct: 0, level: 'ok', caption: '', bar: 'dashed', title: TOTAL_TIP }
  }
  return [cpu, mem, disk, traffic]
})

const dim = computed(() => !!data.value && !data.value.online)

/** the meter has a real percentage (a progressbar for screen readers) */
function hasValue(m: Meter): boolean {
  return m.bar === 'fill' && m.text !== '—'
}
</script>

<template>
  <div class="sy-ssb">
    <div class="sy-ssb-grid" :class="{ 'sy-ssb-off': dim }" :aria-busy="(data?.connecting) || undefined">
      <div v-for="m in meters" :key="m.key" class="sy-ssb-m" :title="m.title">
        <div class="sy-ssb-head">
          <component :is="m.icon" class="sy-ssb-icon" aria-hidden="true" />
          <RouterLink v-if="m.link" :to="{ name: 'usage', query: { tab: 'servers' } }" class="sy-ssb-label sy-ssb-link" title="流量与用量">
            {{ m.label }}
          </RouterLink>
          <span v-else class="sy-ssb-label">{{ m.label }}</span>
          <span class="sy-ssb-pct sy-num">
            <template v-if="m.text !== '—' && m.bar === 'fill'">
              <ExclamationCircleFilled v-if="m.level === 'warn'" class="sy-ssb-warn-i" aria-hidden="true" />
              <CloseCircleFilled v-else-if="m.level === 'bad'" class="sy-ssb-bad-i" aria-hidden="true" />
              <span v-if="m.level !== 'ok'" class="sr-only">{{ m.level === 'bad' ? '过高' : '偏高' }}</span>
            </template>
            {{ m.text }}
          </span>
        </div>
        <span v-if="m.bar === 'dashed'" class="sy-ssb-dash" aria-hidden="true" />
        <!-- no data / no quota: the track only, hidden from screen readers (the 「—」 / 「不限」 text says it; a progressbar would read 0%) -->
        <span v-else-if="!hasValue(m)" class="sy-ssb-bar" aria-hidden="true" />
        <span
          v-else
          class="sy-ssb-bar"
          role="progressbar"
          :aria-label="m.label"
          :aria-valuenow="Math.min(100, Math.round(m.pct))"
          :aria-valuetext="m.text"
          aria-valuemin="0"
          aria-valuemax="100"
        >
          <span v-if="m.bar === 'fill'" class="sy-ssb-fill" :class="`sy-ssb-${m.level}`" :style="{ width: `${m.pct}%` }" />
        </span>
        <!-- the load caption: a narrow meter keeps load1 (all three in the title) -->
        <div v-if="m.load" class="sy-ssb-cap sy-num">
          <span class="sy-ssb-load-k">负载 </span>{{ m.load.first }}<span class="sy-ssb-load-rest">{{ m.load.rest }}</span>
        </div>
        <div v-else-if="m.caption" class="sy-ssb-cap sy-num" :title="m.caption">
          {{ m.caption }}
        </div>
        <div v-else class="sy-ssb-cap sy-ssb-cap-none" aria-hidden="true">
          —
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sy-ssb {
  display: flex;
  flex-direction: column;
  gap: 8px;
  min-width: 0;
}
.sy-ssb-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  /* 8 between the meter rows (a meter is 20 + 4 + 4 + 4 + 18 = 50: the block is 108) */
  gap: 8px 12px;
}
.sy-ssb-m {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.sy-ssb-head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: 13px;
  line-height: 20px;
}
.sy-ssb-icon {
  flex: none;
  font-size: 14px;
  color: var(--sy-faint);
}
.sy-ssb-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--sy-muted);
}
.sy-ssb-link:hover { color: var(--sy-accent); }
.sy-ssb-pct {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-weight: 600;
  color: var(--sy-fg);
  font-variant-numeric: tabular-nums;
}
.sy-ssb-pct :deep(.anticon) { font-size: 12px; }
.sy-ssb-warn-i { color: var(--sy-warn); }
.sy-ssb-bad-i { color: var(--sy-bad); }
.sy-ssb-bar {
  display: block;
  height: 4px;
  border-radius: 2px;
  background: var(--sy-line);
  overflow: hidden;
}
/* the same 4px as a bar (a card with 开机以来 is not taller than one with 本期流量) */
.sy-ssb-dash {
  display: block;
  height: 4px;
  background: repeating-linear-gradient(90deg, var(--sy-line-strong) 0 4px, transparent 4px 7px) center / 100% 1px no-repeat;
}
.sy-ssb-fill {
  display: block;
  height: 100%;
  border-radius: 2px;
  transition: width .4s ease-out, background-color .2s;
}
.sy-ssb-ok { background: var(--sy-ok); }
.sy-ssb-warn { background: var(--sy-warn); }
.sy-ssb-bad { background: var(--sy-bad); }
.sy-ssb-off .sy-ssb-fill { opacity: .5; }
.sy-ssb-off .sy-ssb-pct { color: var(--sy-muted); }
.sy-ssb-cap {
  height: 18px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
/* 「负载 0.20 · 0.16 · 0.15」 needs ~120 px: drop the word first, then load5 / load15 */
@container (max-width: 130px) {
  .sy-ssb-load-k { display: none; }
}
@container (max-width: 100px) {
  .sy-ssb-load-rest { display: none; }
}
</style>
