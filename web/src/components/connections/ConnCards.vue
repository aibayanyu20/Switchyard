<script setup lang="ts">
import type { ConnRow, RequestLogRow } from '@/api/types'
import { computed, ref, shallowRef, watch } from 'vue'
import ConnDeviceName from '@/components/connections/ConnDeviceName.vue'
import ConnResult from '@/components/connections/ConnResult.vue'
import ConnRoute from '@/components/connections/ConnRoute.vue'
import { agoText, bytesText, clockText, connTarget, connTargetTip, deviceView, durationText, exactTime, logResultView, netLabel, rateText, routeView, ruleView } from '@/utils/connections'

/**
 * v0.32 the 连接 page on a phone: one small card per connection / request instead of the table
 * (nothing scrolls sideways). Line 1 the target, line 2 device · 线路 (or the result), line 3
 * the numbers. The first 50 are shown, 「再显示 50 条」 adds more. Tapping the target opens the
 * card's details (the whole target and IP, the raw rule, the 线路, why it failed): phones have no
 * hover tooltips.
 */
const props = withDefaults(defineProps<{
  mode: 'live' | 'closed' | 'log'
  rows: Array<ConnRow | RequestLogRow>
  now: number
  closing?: Set<string>
  /** false: a saved day (every row given is shown, 加载更多 adds more; the clock time instead of 「12 秒前」) */
  live?: boolean
  /** a saved day: the server's UTC offset that day (its clock times) */
  offsetMin?: number
}>(), { live: true })
const emit = defineEmits<{ close: [row: ConnRow] }>()

const STEP = 50
const shown = ref(STEP)
watch(() => props.mode, () => { shown.value = STEP })
const visible = computed(() => (props.live ? props.rows.slice(0, shown.value) : props.rows))
const timeText = (iso: string | undefined) => (props.live ? agoText(iso, props.now) : clockText(iso, props.offsetMin))

const conn = (r: ConnRow | RequestLogRow) => r as ConnRow
const log = (r: ConnRow | RequestLogRow) => r as RequestLogRow
const keyOf = (r: ConnRow | RequestLogRow) => (props.mode === 'live' ? (r as ConnRow).id : `${r.seq ?? (r as ConnRow).id}`)

/** the cards whose details are open (by key) */
const open = shallowRef(new Set<string>())
watch(() => props.mode, () => { open.value = new Set() })
function toggle(k: string) {
  const s = new Set(open.value)
  if (!s.delete(k))
    s.add(k)
  open.value = s
}
function details(r: ConnRow | RequestLogRow): Array<[string, string]> {
  const rule = ruleView(r)
  const out: Array<[string, string]> = [
    ['目标', connTargetTip(r)],
    ['设备', deviceView(r).tip],
    ['规则', rule.tip !== rule.text ? `${rule.text}（${rule.tip}）` : rule.text],
    ['线路', routeView(r.route).tip],
  ]
  if (props.mode === 'log') {
    const f = logResultView(log(r)).failed
    if (f)
      out.push(['失败', f.tip])
    out.push(['时间', exactTime(log(r).time)])
  }
  else {
    out.push(['开始', exactTime(conn(r).start)])
    if (props.mode === 'closed')
      out.push(['结束', exactTime(conn(r).end)])
  }
  return out
}
</script>

<template>
  <ul class="sy-cc" :aria-label="mode === 'log' ? '请求日志' : mode === 'closed' ? '已结束的连接' : '正在连接'">
    <li v-for="r in visible" :key="keyOf(r)" class="sy-cc-card" :class="{ 'sy-cc-closing': mode === 'live' && closing?.has(conn(r).id) }">
      <button type="button" class="sy-cc-top" :aria-expanded="open.has(keyOf(r))" :aria-label="`${connTarget(r)}：${open.has(keyOf(r)) ? '收起详情' : '看详情'}`" @click="toggle(keyOf(r))">
        <span class="sy-cc-target" :class="{ 'sy-cc-wrap': open.has(keyOf(r)) }">{{ connTarget(r) }}</span>
        <span v-if="r.network" class="sy-cc-net">{{ netLabel(r.network) }}</span>
        <span v-if="mode === 'log'" class="sy-cc-time sy-num" :title="exactTime(log(r).time)">{{ timeText(log(r).time) }}</span>
        <span v-else-if="mode === 'closed'" class="sy-cc-time sy-num" :title="exactTime(conn(r).end)">{{ timeText(conn(r).end) }}</span>
      </button>
      <dl v-if="open.has(keyOf(r))" class="sy-cc-detail">
        <template v-for="[k, v] in details(r)" :key="k">
          <dt>{{ k }}</dt>
          <dd>{{ v }}</dd>
        </template>
      </dl>
      <div class="sy-cc-mid">
        <ConnDeviceName :device="r.device" :source-ip="r.sourceIp" class="sy-cc-dev" />
        <span class="sy-cc-dot" aria-hidden="true">·</span>
        <ConnResult v-if="mode === 'log'" :row="log(r)" class="sy-cc-route" />
        <ConnRoute v-else :route="r.route" class="sy-cc-route" />
      </div>
      <div v-if="mode !== 'log'" class="sy-cc-nums sy-num">
        <template v-if="mode === 'live'">
          <span><span class="sy-cc-down" aria-hidden="true">↓</span><span class="sr-only">下载速度</span> {{ rateText(conn(r).downRate) }}</span>
          <span><span class="sy-cc-up" aria-hidden="true">↑</span><span class="sr-only">上传速度</span> {{ rateText(conn(r).upRate) }}</span>
        </template>
        <template v-else>
          <span><span class="sy-cc-down" aria-hidden="true">↓</span><span class="sr-only">已下载</span> {{ bytesText(conn(r).down) }}</span>
          <span><span class="sy-cc-up" aria-hidden="true">↑</span><span class="sr-only">已上传</span> {{ bytesText(conn(r).up) }}</span>
        </template>
        <span class="sy-cc-faint">{{ durationText(conn(r).durationSec) }}</span>
        <a-button v-if="mode === 'live'" type="link" size="small" class="sy-cc-close" :loading="closing?.has(conn(r).id)" :aria-label="`断开 ${connTarget(r)}`" @click="emit('close', conn(r))">
          断开
        </a-button>
      </div>
    </li>
  </ul>
  <div v-if="live && rows.length > shown" class="sy-cc-more">
    <a-button block @click="shown += STEP">
      再显示 {{ Math.min(STEP, rows.length - shown) }} 条（共 {{ rows.length }} 条）
    </a-button>
  </div>
</template>

<style scoped>
.sy-cc {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-cc-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 10px 12px;
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-cc-closing { opacity: .45; }
.sy-cc-top {
  width: 100%;
  margin: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  text-align: start;
  cursor: pointer;
  border-radius: var(--sy-radius-sm);
}
.sy-cc-top,
.sy-cc-mid,
.sy-cc-nums {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.sy-cc-target {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-cc-wrap {
  overflow: visible;
  white-space: normal;
  overflow-wrap: anywhere;
}
.sy-cc-detail {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 2px 8px;
  margin: 2px 0;
  font-size: 12px;
  line-height: 18px;
}
.sy-cc-detail dt { color: var(--sy-muted); }
.sy-cc-detail dd {
  margin: 0;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--sy-fg);
}
.sy-cc-net {
  flex: none;
  font-size: 11px;
  line-height: 16px;
  color: var(--sy-faint);
}
.sy-cc-time {
  flex: none;
  margin-inline-start: auto;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
.sy-cc-mid {
  font-size: 13px;
  line-height: 22px;
}
.sy-cc-dev {
  flex: 0 1 auto;
  min-width: 0;
  max-width: 45%;
}
.sy-cc-dot {
  flex: none;
  color: var(--sy-faint);
}
.sy-cc-route {
  flex: 1 1 auto;
  min-width: 0;
}
.sy-cc-nums {
  gap: 12px;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-fg);
}
.sy-cc-down { color: var(--sy-down); }
.sy-cc-up { color: var(--sy-up); }
.sy-cc-faint { color: var(--sy-faint); }
.sy-cc-nums > .sy-cc-close {
  margin-inline-start: auto;
  height: 22px;
  padding: 0;
}
.sy-cc-more { margin-top: 8px; }
</style>
