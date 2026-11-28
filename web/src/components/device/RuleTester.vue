<script setup lang="ts">
import type { ExplainResult } from '@/api/types'
import { computed, ref } from 'vue'
import { devicesApi } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useNodesStore } from '@/stores/nodes'
import { LAYER_META, layerHitText } from '@/utils/layers'
import { describeOutbound } from '@/utils/rules'

const props = defineProps<{ deviceId: number, dirty: boolean }>()
const emit = defineEmits<{ result: [r: ExplainResult | null] }>()

const target = ref('')
const loading = ref(false)
const result = ref<ExplainResult | null>(null)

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
const verdict = computed(() => {
  const r = result.value
  if (!r)
    return ''
  const how = describeOutbound(r.outbound, nodesStore.label)
  return `${layerHitText(r)}，${how}。`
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
function tryExample(x: string) {
  target.value = x
  void run()
}
</script>

<template>
  <a-card title="试一试：这个网站会走哪里？" variant="borderless">
    <a-input-search
      v-model:value="target"
      placeholder="输入一个网址，看看它会走哪里，例如 api.openai.com"
      enter-button="测试"
      :loading="loading"
      allow-clear
      class="mono-input"
      @search="run"
      @clear="clear"
    />
    <div class="mt-2 flex flex-wrap items-center gap-1.5">
      <span class="text-[12px] color-ant-text-tertiary">试试：</span>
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
    <div v-if="result" class="mt-3 grid gap-2" aria-live="polite">
      <div class="flex flex-wrap items-center gap-2">
        <span class="mono">{{ target2 }}</span>
        <a-tag :bordered="false">
          {{ result.isIp ? 'IP' : '域名' }}
        </a-tag>
        <span class="color-ant-text-tertiary">→</span>
        <OutboundTag :value="result.outbound" />
        <span v-if="result.layer" class="sy-chip" :class="`sy-chip-${LAYER_META[result.layer].tone}`">由{{ LAYER_META[result.layer].name }}决定</span>
      </div>
      <div class="text-[13px]">
        访问 <span class="mono">{{ target2 }}</span> 时：{{ verdict }}
      </div>
      <div v-if="result.reason" class="text-[12px] color-ant-text-tertiary">
        详细原因：{{ result.reason }}
      </div>
      <a-alert v-if="uncertainText" type="warning" show-icon title="结果可能不准" :description="uncertainText" />
    </div>
  </a-card>
</template>

<style scoped>
.sy-example { cursor: pointer; }
.sy-example:hover { color: var(--sy-accent); background: var(--sy-accent-soft); }
.mono-input :deep(input) {
  font-family: var(--sy-font-mono);
  font-size: 13px;
}
</style>
