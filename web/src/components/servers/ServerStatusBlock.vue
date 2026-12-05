<script setup lang="ts">
import type { ServerLiveStatus } from '@/api/types'
import type { ProbeState } from '@/utils/serverStatus'
import { computed } from 'vue'
import { useNow } from '@/composables/useNow'
import { formatUptime, liveUptime, osKind, osLabel } from '@/utils/serverStatus'

/** 服务器实时状态 on a 服务器 card: OS, CPU / 内存 / 磁盘 bars, traffic, rates, uptime (pulled over SSH). */
const props = defineProps<{
  state: ProbeState
  /** the raw entry (for the ticking uptime) */
  status?: ServerLiveStatus
  /** Date.now() when `status` arrived */
  fetchedAt: number
  os: string
  arch: string
}>()

// one tick a second for 运行时间
const now = useNow(1000)

// the saved values come with a deploy; a server never deployed has only the live ones
const os = computed(() => props.os || props.status?.os || '')
const kind = computed(() => osKind(os.value))
const label = computed(() => osLabel(os.value, props.arch || props.status?.arch || ''))
const uptime = computed(() => (props.status ? formatUptime(liveUptime(props.status, props.fetchedAt, Math.max(now.value, props.fetchedAt))) : ''))

const OS_MARK: Record<string, { color: string, letter: string }> = {
  ubuntu: { color: '#E95420', letter: 'U' },
  debian: { color: '#A80030', letter: 'D' },
  centos: { color: '#932279', letter: 'C' },
  alpine: { color: '#0D597F', letter: 'A' },
  other: { color: 'var(--sy-faint)', letter: 'L' },
}
const mark = computed(() => OS_MARK[kind.value]!)

/** 开机以来 is not 本期流量 (the quota line below): say so */
const TOTAL_TIP = '开机以来所有网卡的上传 / 下载总量，服务器重启后从 0 开始；和「本期流量」不是一回事'
</script>

<template>
  <div v-if="state.kind === 'none'" class="text-body-sm text-sy-faint">
    {{ state.text }}
  </div>
  <div v-else-if="state.kind === 'waiting'" class="text-body-sm sy-break" :class="state.error ? 'text-sy-warn' : 'text-sy-faint'">
    {{ state.error ? `实时状态：${state.error}` : '正在连接服务器获取实时状态…' }}
  </div>
  <div v-else class="sy-ssb" :class="{ 'sy-ssb-off': !state.online }" :aria-busy="state.connecting || undefined">
    <span class="sy-ssb-k">系统</span>
    <span class="sy-ssb-v sy-row gap-1.5!">
      <svg class="sy-ssb-os flex-none" viewBox="0 0 16 16" width="16" height="16" aria-hidden="true">
        <circle cx="8" cy="8" r="8" :fill="mark.color" />
        <text x="8" y="11.5" text-anchor="middle" font-size="10" font-weight="700" fill="#fff">{{ mark.letter }}</text>
      </svg>
      <span class="truncate">{{ label }}</span>
    </span>

    <template v-for="row in [{ k: 'CPU', b: state.cpu }, { k: '内存', b: state.mem }, { k: '磁盘', b: state.disk }]" :key="row.k">
      <span class="sy-ssb-k">{{ row.k }}</span>
      <span class="sy-ssb-v">
        <span class="sy-row gap-1.5! min-w-0">
          <span class="mono sy-ssb-num">{{ row.b.text }}</span>
          <span v-if="row.b.caption" class="text-caption text-sy-faint mono truncate">{{ row.b.caption }}</span>
        </span>
        <span class="sy-ssb-bar" role="progressbar" :aria-label="row.k" :aria-valuenow="Math.round(row.b.pct)" aria-valuemin="0" aria-valuemax="100">
          <span class="sy-ssb-fill" :class="`sy-ssb-${row.b.level}`" :style="{ width: `${row.b.pct}%` }" />
        </span>
      </span>
    </template>

    <span class="sy-ssb-k" :title="TOTAL_TIP">开机以来</span>
    <span class="sy-ssb-v mono sy-ssb-pair" :title="TOTAL_TIP">
      <span><span class="sy-ssb-up" aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ state.total.up }}</span>
      <span><span class="sy-ssb-down" aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ state.total.down }}</span>
    </span>

    <span class="sy-ssb-k" title="现在每秒的上传 / 下载速度">网络</span>
    <span class="sy-ssb-v mono sy-ssb-pair" title="现在每秒的上传 / 下载速度">
      <span><span class="sy-ssb-up" aria-hidden="true">↑</span><span class="sr-only">上传</span> {{ state.rate.up }}</span>
      <span><span class="sy-ssb-down" aria-hidden="true">↓</span><span class="sr-only">下载</span> {{ state.rate.down }}</span>
    </span>

    <span class="sy-ssb-k">运行时间</span>
    <span class="sy-ssb-v mono">{{ uptime }}</span>

    <div v-if="state.connecting" class="sy-ssb-err text-caption text-sy-faint">
      正在连接服务器，先显示上一次的数据…
    </div>
    <div v-else-if="state.error" class="sy-ssb-err text-caption text-sy-warn sy-break">
      已离线：{{ state.error }}（显示的是最后一次数据）
    </div>
    <div v-else-if="!state.online" class="sy-ssb-err text-caption text-sy-faint">
      已离线，显示的是最后一次数据
    </div>
  </div>
</template>

<style scoped>
.sy-ssb {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  align-items: baseline;
  gap: 6px 12px;
  font-size: 13px;
  line-height: 20px;
}
.sy-ssb-k {
  color: var(--sy-muted);
  white-space: nowrap;
}
.sy-ssb-v {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
  color: var(--sy-fg);
  font-variant-numeric: tabular-nums;
}
.sy-ssb-v.sy-row { flex-direction: row; }
.sy-ssb-os { align-self: center; }
.sy-ssb-num { flex: none; }
.sy-ssb-pair {
  flex-direction: row;
  flex-wrap: wrap;
  gap: 0 14px;
}
.sy-ssb-up { color: var(--sy-up); }
.sy-ssb-down { color: var(--sy-down); }
.sy-ssb-bar {
  display: block;
  height: 4px;
  border-radius: 2px;
  background: var(--sy-line);
  overflow: hidden;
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
.sy-ssb-off .sy-ssb-v { color: var(--sy-muted); }
.sy-ssb-off .sy-ssb-fill { opacity: .5; }
.sy-ssb-err { grid-column: 1 / -1; }
</style>
