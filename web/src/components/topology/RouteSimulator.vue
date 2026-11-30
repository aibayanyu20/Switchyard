<script setup lang="ts">
import type { SimResult, SimulateResponse, SimVia, TopoClient } from '@/api/types'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { ApiError, topologyApi } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { LAYER_META, layerHitText, uncertainNotes } from '@/utils/layers'
import { isUncertain, layoutSimFlow, reasonWhy, SIM_SLOTS, splitTargets, targetLabel } from '@/utils/simFlow'

/** 模拟请求 (v0.11): type URLs, see which rule and exit each one takes, drawn as a flow. */
const props = defineProps<{
  clients: readonly TopoClient[]
  /** preselect this device (topology ?focus=device:<id>) */
  focusDeviceId?: number | null
}>()

const nodesStore = useNodesStore()
const relaysStore = useRelaysStore()
void nodesStore.ensure()
void relaysStore.ensure()

const devices = computed(() => props.clients.filter(c => c.kind === 'device' && c.deviceId))
const deviceOptions = computed(() => devices.value.map(c => ({
  label: `${c.name}${c.enabled ? '' : '（已停用）'}`,
  value: c.deviceId!,
})))
const deviceId = ref<number | undefined>(props.focusDeviceId ?? devices.value[0]?.deviceId)
watch(() => props.focusDeviceId, (v) => {
  if (v)
    deviceId.value = v
})
watch(devices, (list) => {
  if (!list.some(c => c.deviceId === deviceId.value))
    deviceId.value = list[0]?.deviceId
})
const client = computed(() => devices.value.find(c => c.deviceId === deviceId.value))
const via = ref<SimVia>('proxy')
const viaOptions = [{ label: '代理端口', value: 'proxy' }, { label: '旁路由', value: 'gateway' }]
// the topology polls every 10 s with fresh objects: reset only when the
// device or its mode really changes, never the user's 旁路由 choice
watch([() => client.value?.deviceId, () => client.value?.mode], ([, mode]) => {
  via.value = mode === 'gateway' ? 'gateway' : 'proxy'
}, { immediate: true })

const text = ref('')
const parsed = computed(() => splitTargets(text.value))
const examples = [
  { label: 'ChatGPT', value: 'chatgpt.com' },
  { label: 'GitHub', value: 'github.com' },
  { label: 'Google', value: 'www.google.com' },
  { label: 'YouTube', value: 'www.youtube.com' },
  { label: 'Netflix', value: 'netflix.com' },
  { label: '哔哩哔哩', value: 'www.bilibili.com' },
  { label: '淘宝', value: 'www.taobao.com' },
  { label: '8.8.8.8', value: '8.8.8.8' },
]
function addExample(v: string) {
  const cur = parsed.value.targets
  if (cur.includes(v))
    return
  text.value = [...cur, v].slice(-SIM_SLOTS).join('\n')
}
function useAllExamples() {
  text.value = examples.slice(0, 6).map(e => e.value).join('\n')
}

// ---- run (auto, debounced) ----
const loading = ref(false)
const error = ref('')
const resp = ref<SimulateResponse | null>(null)
let seq = 0
let timer: ReturnType<typeof setTimeout> | undefined
async function run() {
  const targets = parsed.value.targets
  const id = deviceId.value
  if (!id || !targets.length) {
    ++seq // an in-flight answer must not bring old results back
    loading.value = false
    resp.value = null
    error.value = ''
    return
  }
  const mine = ++seq
  loading.value = true
  try {
    const r = await topologyApi.simulate(id, targets, client.value?.mode === 'both' ? via.value : undefined)
    if (mine === seq) {
      resp.value = r
      error.value = ''
    }
  }
  catch (e) {
    if (mine === seq) {
      resp.value = null
      error.value = e instanceof ApiError ? [e.message, ...e.problems].filter(Boolean).join('：') : '模拟失败，请稍后再试'
    }
  }
  finally {
    if (mine === seq)
      loading.value = false
  }
}
watch([() => parsed.value.targets.join('\n'), deviceId, via], () => {
  clearTimeout(timer)
  timer = setTimeout(() => void run(), 500)
})
onBeforeUnmount(() => clearTimeout(timer))

// ---- diagram ----
const flow = computed(() => {
  const r = resp.value
  if (!r?.results.length)
    return null
  return layoutSimFlow(r.results, r.device.name, r.via, {
    outboundLabel: ref => nodesStore.label(ref),
    node: (id) => {
      const n = nodesStore.nodes.find(x => x.id === id)
      return n ? { name: n.name, server: n.server, protocol: n.protocol, serverName: n.serverName } : undefined
    },
    relay: (id) => {
      const rl = relaysStore.byId(id)
      return rl ? { name: rl.name, host: rl.host } : undefined
    },
  })
})
/** hovered or pinned target (others dim) */
const hover = ref<number | null>(null)
const pinned = ref<number | null>(null)
const active = computed(() => hover.value ?? pinned.value)
watch(resp, () => {
  pinned.value = null
  hover.value = null
})
function boxDim(targets: number[]): boolean {
  return active.value !== null && !targets.includes(active.value)
}
function togglePin(i: number) {
  pinned.value = pinned.value === i ? null : i
}

// ---- result details ----
const openSteps = ref(new Set<number>())
function toggleSteps(i: number) {
  const s = new Set(openSteps.value)
  if (s.has(i))
    s.delete(i)
  else s.add(i)
  openSteps.value = s
}
function hitText(r: SimResult): string {
  return layerHitText(r)
}
/** start of the server's ipOnlyNote (internal/compiler/explain.go) */
const IP_ONLY_MARK = '（目标为域名，前面规则中的 IP 段'
function hitWhy(r: SimResult): string {
  if (r.why)
    return r.why
  const why = reasonWhy(r.reason)
  const i = why.indexOf(IP_ONLY_MARK)
  return i >= 0 ? why.slice(0, i) : why
}
function stepLabel(r: SimResult, k: number): string {
  const st = r.steps![k]!
  return `${LAYER_META[st.layer].name} #${st.layerIndex + 1}${st.note ? `「${st.note}」` : ''}`
}
const VERDICT = { yes: { icon: '✓', cls: 'v-yes', text: '命中' }, no: { icon: '–', cls: 'v-no', text: '不符合' }, unknown: { icon: '?', cls: 'v-unk', text: '无法判断，跳过' } } as const
function setText(r: SimResult): string {
  return (r.ruleSetsUsed ?? []).filter(u => !u.error).map(u => `${u.kind}:${u.name}`).join('、')
}
function setErrors(r: SimResult): string[] {
  return (r.ruleSetsUsed ?? []).filter(u => u.error).map(u => `${u.kind}:${u.name}：${u.error}`)
}
</script>

<template>
  <SectionCard title="模拟请求" description="输入网址，看看它会命中哪条规则、从哪个出口出去。会把 geosite / geoip 规则集下载下来对照，比设备页的测试更准。">
    <div class="sim-root grid gap-3">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-body-sm">从</span>
        <a-select
          v-model:value="deviceId"
          :options="deviceOptions"
          class="min-w-[180px]"
          placeholder="选择设备"
          aria-label="从哪台设备发出"
          show-search
          option-filter-prop="label"
        />
        <template v-if="client?.mode === 'both'">
          <span class="text-body-sm">经过</span>
          <a-segmented v-model:value="via" :options="viaOptions" size="small" aria-label="从哪个入口进来" />
        </template>
        <span class="text-body-sm">发出请求</span>
        <a-spin v-if="loading" size="small" class="ml-1" />
      </div>
      <a-textarea
        v-model:value="text"
        :auto-size="{ minRows: 2, maxRows: 6 }"
        class="mono"
        placeholder="输入网址、域名或 IP，可以一次填多个（换行或空格分开，最多 8 个），例如 chatgpt.com github.com"
        aria-label="要模拟的网址"
      />
      <div class="flex flex-wrap items-center gap-1.5">
        <span class="text-caption color-ant-text-tertiary">加一个：</span>
        <a-tag
          v-for="x in examples"
          :key="x.value"
          class="sy-example m-0!"
          :bordered="false"
          :title="x.value"
          role="button"
          tabindex="0"
          @click="addExample(x.value)"
          @keydown.enter="addExample(x.value)"
        >
          {{ x.label }}
        </a-tag>
        <a class="text-caption ml-1" role="button" tabindex="0" @click="useAllExamples" @keydown.enter="useAllExamples">一键填几个常用网站</a>
      </div>
      <div v-if="parsed.dropped" class="text-caption color-ant-warning">
        一次最多 8 个，多出来的 {{ parsed.dropped }} 个没有模拟。
      </div>
      <a-alert v-if="!devices.length" type="info" show-icon title="还没有设备，先添加一台设备再来模拟" />
      <a-alert v-if="error" type="error" show-icon :title="error" />

      <!-- flow diagram -->
      <div v-if="flow" class="sim-scroll overflow-x-auto" aria-label="请求流向图">
        <svg
          :viewBox="`0 0 ${flow.width} ${flow.height}`"
          :style="{ width: '100%', maxWidth: `${flow.width}px`, minWidth: `${Math.round(flow.width * 0.72)}px` }"
          role="img"
          class="block h-auto"
        >
          <title>模拟请求的流向：每个网址一条彩色线</title>
          <text v-for="c in flow.cols" :key="c.col" class="sim-head" :x="c.x + c.w / 2" y="16" text-anchor="middle">{{ c.title }}</text>
          <g>
            <path
              v-for="p in flow.paths"
              :key="p.target"
              :d="p.d"
              class="sim-path"
              :class="[`slot-${p.slot}`, { 'is-dim': active !== null && active !== p.target, 'is-unc': p.uncertain, 'is-active': active === p.target }]"
            />
          </g>
          <g
            v-for="b in flow.boxes"
            :key="b.id"
            class="sim-box"
            :class="[`tone-${b.tone}`, { 'is-dim': boxDim(b.targets), 'is-target': b.col === 'target' }]"
            :transform="`translate(${b.x},${b.y})`"
            :tabindex="b.col === 'target' ? 0 : undefined"
            :role="b.col === 'target' ? 'button' : undefined"
            :aria-label="b.title"
            @pointerenter="(e: PointerEvent) => { if (b.col === 'target' && e.pointerType === 'mouse') hover = b.targets[0]! }"
            @pointerleave="hover = null"
            @click="b.col === 'target' && togglePin(b.targets[0]!)"
            @keydown.enter.prevent="b.col === 'target' && togglePin(b.targets[0]!)"
          >
            <title>{{ b.title }}</title>
            <rect class="sim-rect" :width="b.w" :height="b.h" rx="8" />
            <rect v-if="b.col === 'target'" class="sim-swatch" :class="`slot-${b.targets[0]}`" x="0" y="6" width="4" :height="b.h - 12" rx="2" />
            <text class="sim-label" x="12" y="19">{{ b.label }}</text>
            <text v-if="b.sub" class="sim-sub" x="12" y="35">{{ b.sub }}</text>
          </g>
        </svg>
      </div>

      <!-- per-target details (also the accessible table view of the diagram) -->
      <div v-if="resp?.results.length" class="grid gap-2" aria-live="polite">
        <div
          v-for="(r, i) in resp.results"
          :key="`${i}:${r.target}`"
          class="sim-card"
          :class="{ 'is-active': active === i }"
          @pointerenter="(e: PointerEvent) => { if (e.pointerType === 'mouse') hover = i }"
          @pointerleave="hover = null"
        >
          <div class="flex flex-wrap items-center gap-2">
            <span class="sim-dot" :class="`slot-${i}`" aria-hidden="true" />
            <span class="mono sy-break font-500">{{ targetLabel(r) }}</span>
            <span class="text-caption color-ant-text-tertiary">→</span>
            <OutboundTag :value="r.outbound" />
            <span v-if="r.relayId && !r.outbound.startsWith('relay:')" class="sy-chip sy-chip-signal">经中转机 {{ relaysStore.byId(r.relayId)?.name ?? `#${r.relayId}` }}</span>
            <span v-if="isUncertain(r)" class="sy-chip sy-chip-signal">可能不准</span>
          </div>
          <div class="text-body-sm mt-1">
            {{ hitText(r) }}<span v-if="r.layer && r.layer !== 'default' && r.layer !== 'builtin'" class="color-ant-text-tertiary">：{{ hitWhy(r) }}</span>
          </div>
          <div v-if="r.reason.includes(IP_ONLY_MARK)" class="text-caption color-ant-text-tertiary mt-1">
            经代理端口发来的是域名，sing-box 不会先查它的 IP，所以 IP 段 / geoip 类规则对它不起作用。
          </div>
          <div v-if="r.resolvedIp" class="text-caption color-ant-text-tertiary mt-1">
            旁路由按 DNS 解析结果 <span class="mono">{{ r.resolvedIp }}</span> 判断 IP 类规则（用的是服务器本机的 DNS，和设备实际拿到的可能不同）
          </div>
          <div v-if="r.dnsError" class="text-caption color-ant-warning mt-1">
            {{ r.dnsError }}
          </div>
          <div v-if="setText(r)" class="text-caption color-ant-text-tertiary mt-1">
            已对照规则集：<span class="mono">{{ setText(r) }}</span>
          </div>
          <ul v-if="uncertainNotes(r.reason).length || setErrors(r).length" class="sim-notes text-caption mt-1">
            <li v-for="n in setErrors(r)" :key="n">
              规则集没下载下来：{{ n }}
            </li>
            <li v-for="n in uncertainNotes(r.reason)" :key="n">
              {{ n }}
            </li>
          </ul>
          <div v-if="r.steps?.length" class="text-caption mt-1">
            <a role="button" tabindex="0" :aria-expanded="openSteps.has(i)" @click="toggleSteps(i)" @keydown.enter.prevent="toggleSteps(i)">
              {{ openSteps.has(i) ? '收起' : `依次检查了 ${r.steps.length}${r.stepsTruncated ? '+' : ''} 条规则` }}
            </a>
            <ol v-if="openSteps.has(i)" class="sim-steps">
              <li v-for="(st, k) in r.steps" :key="k" :class="VERDICT[st.verdict].cls">
                <span class="sim-v" :title="VERDICT[st.verdict].text">{{ VERDICT[st.verdict].icon }}</span>
                <span>{{ stepLabel(r, k) }}</span>
                <span class="color-ant-text-tertiary">→</span>
                <OutboundTag :value="st.outbound" class="sim-step-out" />
                <span v-if="st.verdict === 'yes' && st.why" class="color-ant-text-tertiary sy-break">{{ st.why }}</span>
                <span v-else-if="st.verdict === 'unknown'" class="color-ant-warning">无法判断，先跳过</span>
              </li>
              <li v-if="r.stepsTruncated" class="v-no">
                …（只显示前 {{ r.steps.length }} 条）
              </li>
            </ol>
          </div>
        </div>
      </div>
      <div v-else-if="!loading && !error && devices.length" class="text-caption color-ant-text-tertiary">
        填好网址后会自动模拟，不用点按钮。
      </div>
    </div>
  </SectionCard>
</template>

<style scoped>
/* categorical slots: dataviz reference palette in fixed order, validated on the
   app surfaces (light #ffffff, dark #151c25); identity is never colour-alone —
   every path starts at a labelled target box and has a card below */
.sim-root {
  --slot-0: #2a78d6; --slot-1: #eb6834; --slot-2: #1baf7a; --slot-3: #eda100;
  --slot-4: #e87ba4; --slot-5: #008300; --slot-6: #6250d6; --slot-7: #e34948;
}
:root[data-theme="dark"] .sim-root {
  --slot-0: #3987e5; --slot-1: #d95926; --slot-2: #199e70; --slot-3: #c98500;
  --slot-4: #d55181; --slot-5: #0ca30c; --slot-6: #9085e9; --slot-7: #e66767;
}
.slot-0 { --c: var(--slot-0); } .slot-1 { --c: var(--slot-1); } .slot-2 { --c: var(--slot-2); } .slot-3 { --c: var(--slot-3); }
.slot-4 { --c: var(--slot-4); } .slot-5 { --c: var(--slot-5); } .slot-6 { --c: var(--slot-6); } .slot-7 { --c: var(--slot-7); }

.sy-example { cursor: pointer; }
.sy-example:hover { color: var(--sy-accent); background: var(--sy-accent-soft); }

.sim-scroll {
  max-width: 100%;
  padding: 4px 0;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
.sim-head {
  fill: var(--sy-muted);
  font-size: 12px;
}
.sim-path {
  fill: none;
  stroke: var(--c);
  stroke-width: 2;
  stroke-linecap: round;
  stroke-dasharray: 8 6;
  animation: sim-flow 0.9s linear infinite;
  transition: opacity 0.15s;
}
.sim-path.is-unc { stroke-dasharray: 3 5; }
.sim-path.is-active { stroke-width: 3; }
.sim-path.is-dim { opacity: 0.12; }
@keyframes sim-flow {
  to { stroke-dashoffset: -14; }
}
@media (prefers-reduced-motion: reduce) {
  .sim-path { animation: none; }
}
.sim-box { transition: opacity 0.15s; }
.sim-box.is-dim { opacity: 0.3; }
.sim-box.is-target { cursor: pointer; }
.sim-box:focus { outline: none; }
.sim-box:focus-visible .sim-rect { stroke: var(--sy-accent); stroke-width: 2; }
.sim-rect {
  fill: var(--sy-surface);
  stroke: var(--sy-line-strong);
  stroke-width: 1;
}
.tone-ok .sim-rect { stroke: var(--sy-ok); }
.tone-bad .sim-rect { stroke: var(--sy-bad); }
.tone-warn .sim-rect { stroke: var(--sy-warn); stroke-dasharray: 4 3; }
.sim-swatch { fill: var(--c); }
.sim-label {
  fill: var(--sy-fg);
  font-size: 13px;
  font-weight: 500;
}
.sim-sub {
  fill: var(--sy-muted);
  font-size: 11px;
}

.sim-card {
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-raised);
  transition: border-color 0.15s;
}
.sim-card.is-active { border-color: var(--sy-line-strong); }
.sim-dot {
  width: 10px;
  height: 10px;
  border-radius: 50%;
  background: var(--c);
  flex: none;
}
.sim-notes {
  margin: 0;
  padding-left: 18px;
  color: var(--sy-warn);
}
.sim-steps {
  margin: 6px 0 0;
  padding-left: 0;
  list-style: none;
  display: grid;
  gap: 4px;
}
.sim-steps li {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
}
.sim-v {
  display: inline-flex;
  justify-content: center;
  width: 16px;
  font-weight: 600;
}
.v-yes .sim-v { color: var(--sy-ok); }
.v-no { color: var(--sy-muted); }
.v-unk .sim-v { color: var(--sy-warn); }
.sim-step-out { font-size: 12px; line-height: 18px; }
</style>
