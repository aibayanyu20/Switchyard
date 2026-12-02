<script setup lang="ts">
import type { ExplainResult } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { devicesApi } from '@/api'
import FailoverTags from '@/components/common/FailoverTags.vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { refRelayId } from '@/utils/relay'
import { LAYER_META, layerHitText, uncertainNotes } from '@/utils/layers'
import { describeOutbound } from '@/utils/rules'

const props = defineProps<{ deviceId: number, dirty: boolean }>()
const emit = defineEmits<{ result: [r: ExplainResult | null] }>()

const target = ref('')
const loading = ref(false)
const result = ref<ExplainResult | null>(null)
const relaysStore = useRelaysStore()
void relaysStore.ensure()
/** v0.7: "→ 经由中转机 X" when the exit is a node chained through a relay */
const viaRelay = computed(() => {
  const r = result.value
  if (!r?.relayId || refRelayId(r.outbound) !== null)
    return ''
  return relaysStore.byId(r.relayId)?.name ?? `#${r.relayId}`
})

async function run() {
  const t = target.value.trim()
  if (!t)
    return
  loading.value = true
  try {
    result.value = await devicesApi.explain(props.deviceId, t)
    emit('result', result.value)
  }
  catch {
    result.value = null
    emit('result', null)
  }
  finally {
    loading.value = false
  }
}

function clear() {
  result.value = null
  emit('result', null)
}

const nodesStore = useNodesStore()

const examples = [
  { label: 'ChatGPT', value: 'chatgpt.com' },
  { label: 'GitHub', value: 'github.com' },
  { label: 'GitHub SSH', value: 'github.com:22' },
  { label: 'Google', value: 'www.google.com' },
  { label: '哔哩哔哩', value: 'www.bilibili.com' },
  { label: 'Netflix', value: 'netflix.com' },
  { label: '内网设备', value: '192.168.1.8' },
  { label: '发邮件', value: 'smtp.gmail.com:587' },
]

const target2 = computed(() => result.value ? `${result.value.host}${result.value.port ? `:${result.value.port}` : ''}` : '')
/** the technical 「为什么」 (hidden by default: the headline + 结果可能不准 box say what matters) */
const whyOpen = ref(false)
watch(result, () => { whyOpen.value = false })
const why = computed(() => {
  const r = result.value
  if (!r)
    return ''
  const how = describeOutbound(r.outbound, nodesStore.label, r.backups)
  return r.reason ? `${how}。${r.reason}` : `${how}。`
})
const uncertainText = computed(() => {
  const r = result.value
  if (!r)
    return ''
  const own = r.uncertain ?? []
  const inherited = Math.max(0, (r.uncertainEffective?.length ?? own.length) - own.length)
  if (!own.length && !inherited)
    return ''
  const parts = own.map(i => `设备第 ${i + 1} 条`)
  if (inherited)
    parts.push(`${inherited} 条继承的`)
  const list = parts.join('、')
  const tail = inherited ? '（继承的规则在「生效规则预览」里标黄）' : ''
  if (r.isIp) {
    // IP target: either the rule has IP 归属地 (geoip), or it has domain
    // conditions that sing-box may still match via the sniffed Host / SNI.
    return `${list}规则没法离线判断：要么用到了「IP 归属地（geoip）」，测试工具不知道 ${r.host} 属于哪个国家/地区；要么写的是网站（域名）条件——你测的是 IP，但真实上网时连接里通常还带着网站名（HTTP Host / HTTPS 的 SNI），sing-box 会按这个网站名去匹配。所以测试时先跳过了它们；实际上网时，${r.host} 有可能先按${list}规则走。${tail}`
  }
  return `${list}规则用到了「网站分类（geosite）」，测试工具没法离线判断 ${r.host} 属不属于这个分类，所以先跳过了它们。实际上网时，如果 ${r.host} 属于那个分类，会先按${list}规则走。${tail}`
})
/**
 * v0.9: the server's per-category notes (来源条件 / 流量类型 / 在线规则集 / IP 版本 …) as a list,
 * turned into plain sentences; empty for older servers (then uncertainText applies).
 */
const NOTE_HINTS: Array<[RegExp, string]> = [
  [/来源条件/, '来源条件：取决于是哪台设备/哪个端口发起的连接，测试工具不知道。'],
  [/流量类型|浏览器类型/, '流量类型 / 浏览器类型：需要看到实际流量才能判断。'],
  [/在线规则集/, '在线规则集：规则集内容在线下载，测试工具无法展开。'],
  [/IP 版本/, 'IP 版本：你测的是域名，服务端不做 DNS 解析，不知道会解析成 IPv4 还是 IPv6。'],
  [/geosite|geoip/, '网站分类 / IP 归属地：测试工具没法离线判断属不属于这个分类。'],
  [/嗅探/, '网站条件：你测的是 IP，但真实上网时连接里通常带着网站名（Host / SNI），可能按网站名命中。'],
]
const notes = computed(() => uncertainNotes(result.value?.reason).map((n) => {
  const who = n.split(/\s(?:依赖|含|使用)/)[0] ?? ''
  const hint = NOTE_HINTS.find(([re]) => re.test(n))?.[1]
  return hint ? `${who}：${hint}` : n
}))
/** 「命中：第 {i} 条例外规则」 for a device-layer hit */
const hitLine = computed(() => {
  const r = result.value
  if (!r)
    return ''
  const layer = r.layer ?? (r.ruleIndex >= 0 ? 'device' : 'default')
  if (layer === 'device')
    return `命中：第 ${(r.layerIndex ?? r.ruleIndex) + 1} 条例外规则${r.note ? `「${r.note}」` : ''}`
  if (layer === 'pre')
    return `${layerHitText(r)}（前置规则排在例外之前，比例外更优先）`
  return layerHitText(r)
})
function tryExample(x: string) {
  target.value = x
  void run()
}
</script>

<template>
  <SectionCard title="试一试：这个网站会走哪里？" description="输入一个网址，看看它会怎么走">
    <a-input-search
      v-model:value="target"
      placeholder="例如 api.openai.com"
      enter-button="测试"
      size="large"
      :loading="loading"
      allow-clear
      class="mono-input"
      aria-label="要测试的网址"
      @search="run"
      @clear="clear"
    />
    <div class="mt-2 flex flex-wrap items-center gap-1.5">
      <span class="text-caption color-ant-text-tertiary">试试：</span>
      <a-tag
        v-for="x in examples"
        :key="x.value"
        class="sy-example m-0!"
        :bordered="false"
        :title="x.value"
        role="button"
        tabindex="0"
        @click="tryExample(x.value)"
        @keydown.enter="tryExample(x.value)"
      >
        {{ x.label }}
      </a-tag>
    </div>
    <a-alert v-if="dirty" type="warning" class="mt-3" show-icon title="测试基于已保存的规则，当前有未保存的修改" />
    <div v-if="result" class="sy-rt-result" aria-live="polite">
      <div class="sy-rt-target">
        <span class="mono sy-break">{{ target2 }}</span>
        <span class="text-caption color-ant-text-tertiary">{{ result.isIp ? 'IP' : '网站' }} · 会走</span>
      </div>
      <div class="sy-rt-out">
        <OutboundTag :value="result.outbound" class="sy-rt-tag" />
        <FailoverTags v-if="result.backups?.length" :primary="result.outbound" :backups="result.backups" :fastest="result.fastest" />
        <span v-if="viaRelay" class="sy-chip sy-chip-signal">经由中转机 {{ viaRelay }}</span>
      </div>
      <div class="text-body-sm sy-row flex-wrap">
        <span>{{ hitLine }}</span>
        <span v-if="result.layer && result.layer !== 'device'" class="sy-chip" :class="`sy-chip-${LAYER_META[result.layer].tone}`">由{{ LAYER_META[result.layer].name }}决定</span>
      </div>
      <div class="text-caption">
        <a role="button" tabindex="0" :aria-expanded="whyOpen" @click="whyOpen = !whyOpen" @keydown.enter.prevent="whyOpen = !whyOpen">{{ whyOpen ? '收起' : '为什么？' }}</a>
        <div v-if="whyOpen" class="mt-1 color-ant-text-tertiary sy-break">
          {{ why }}
        </div>
      </div>
      <a-alert v-if="notes.length" type="warning" show-icon title="结果可能不准：下面这些规则测试时先跳过了，实际上网时可能会先命中">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="n in notes" :key="n">
              {{ n }}
            </li>
          </ul>
        </template>
      </a-alert>
      <a-alert v-else-if="uncertainText" type="warning" show-icon title="结果可能不准" :description="uncertainText" />
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-example { cursor: pointer; }
.sy-example:hover { color: var(--sy-accent); background: var(--sy-accent-soft); }
.mono-input :deep(input) {
  font-family: var(--sy-font-mono);
}
.sy-rt-result {
  display: grid;
  gap: 8px;
  margin-top: 16px;
  padding: 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-raised);
}
.sy-rt-target {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 4px 8px;
}
.sy-rt-out {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sy-rt-out .sy-rt-tag {
  font-size: 16px;
  line-height: 24px;
  padding: 4px 12px;
}
</style>
