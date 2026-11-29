<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'
import type { DeviceCheckResult } from '@/api/types'
import type { Suggestion, SuggestionAction } from '@/components/onboarding/onboarding'
import { CheckCircleFilled, CloseCircleFilled, ThunderboltOutlined } from '@antdv-next/icons'
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError } from '@/api'
import { http } from '@/api/http'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { checkErrorSuggestions, checkSuggestions, countryName } from '@/components/onboarding/onboarding'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useOnboardingStore } from '@/stores/onboarding'
import { formatTime } from '@/utils/format'
import { gatewayCheckSuggestions } from '@/utils/gateway'
import { layerHitText } from '@/utils/layers'

/**
 * 检测连接: the server probes the internet with this device's own credentials; for 旁路由-only
 * devices (`gateway`) it reports whether captured traffic arrived recently instead.
 */
const props = withDefaults(defineProps<{ deviceId: number, bordered?: boolean, gateway?: boolean }>(), { bordered: false, gateway: false })
const gatewayStore = useGatewayStore()

const onboarding = useOnboardingStore()
void useNodesStore().ensure()

const running = ref(false)
const result = shallowRef<DeviceCheckResult | null>(null)
/** request-level failure (409 / 503 / network) */
const failure = shallowRef<{ message: string, suggestions: Suggestion[] } | null>(null)

watch(() => props.deviceId, () => {
  result.value = null
  failure.value = null
})

async function run() {
  running.value = true
  failure.value = null
  try {
    // Same request as devicesApi.check, but silent: this card already explains the
    // failure, so the global error toast would only repeat it. Switch back to
    // devicesApi.check(id, { silent: true }) once the client accepts options.
    const r = await http.post<DeviceCheckResult>(`/devices/${props.deviceId}/check`, undefined, { silent: true })
    result.value = r
    if (r.ok)
      onboarding.markChecked()
  }
  catch (e) {
    result.value = null
    const err = e instanceof ApiError ? e : new ApiError(0, String(e))
    failure.value = checkErrorSuggestions(err)
  }
  finally {
    running.value = false
  }
}

const suggestions = computed<Suggestion[]>(() => {
  if (failure.value)
    return failure.value.suggestions
  if (result.value && !result.value.ok) {
    if (result.value.mode === 'gateway')
      return gatewayCheckSuggestions(result.value.error, gatewayStore.serverIp)
    return checkSuggestions(result.value)
  }
  return []
})

const LINKS: Partial<Record<SuggestionAction, { to: RouteLocationRaw, text: string }>> = {
  latency: { to: '/nodes', text: '去节点页测速' },
  nodes: { to: '/nodes?import=1', text: '导入节点' },
  overview: { to: '/', text: '查看 sing-box 状态' },
  settings: { to: '/system', text: '打开设置' },
  gateway: { to: '/gateway', text: '打开旁路由设置' },
}
const isGatewayResult = computed(() => result.value?.mode === 'gateway' || (!result.value && props.gateway))

const place = computed(() => {
  const r = result.value
  if (!r)
    return ''
  const name = countryName(r.location)
  return r.location && name !== r.location ? `${name}（${r.location}）` : name
})
</script>

<template>
  <a-card :title="gateway ? '检测旁路由流量' : '检测连接'" :variant="bordered ? 'outlined' : 'borderless'">
    <template #extra>
      <a-button type="primary" size="small" :loading="running" @click="run">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        {{ result || failure ? '重新检测' : gateway ? '检测' : '检测连接' }}
      </a-button>
    </template>

    <div v-if="!result && !failure && gateway" class="text-[13px] color-ant-text-secondary leading-relaxed">
      检查最近 5 分钟有没有收到这台设备经旁路由过来的流量，并告诉你它的流量会走哪个出口。
      <span class="color-ant-text-tertiary">（旁路由模式下服务器没法替设备去上网，所以请先在设备上打开任意网页再检测。）</span>
    </div>
    <div v-else-if="!result && !failure" class="text-[13px] color-ant-text-secondary leading-relaxed">
      服务器会用这台设备的用户名密码通过代理访问一次外网，告诉你出口 IP 和所在地区，确认配置是否正确。
      <span class="color-ant-text-tertiary">（它检测的是服务器这一侧；VM 那边能否连上，请用“接入教程 → 验证”里的命令。）</span>
    </div>

    <template v-else-if="result?.ok && isGatewayResult">
      <div class="flex items-center gap-2 mb-3 color-ant-success font-500">
        <CheckCircleFilled />
        <span>最近收到了这台设备的流量，旁路由分流正常</span>
      </div>
      <a-descriptions :column="1" size="small">
        <a-descriptions-item label="来源 IP">
          <span class="mono">{{ result.sourceIp || '—' }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="最后收到">
          {{ formatTime(result.lastSeen) }}
        </a-descriptions-item>
        <a-descriptions-item label="当前连接">
          {{ result.connections ?? 0 }} 个
        </a-descriptions-item>
        <a-descriptions-item label="默认走的出口">
          <OutboundTag :value="result.outbound" />
        </a-descriptions-item>
        <a-descriptions-item v-if="result.layer" label="由谁决定">
          <span class="text-[12.5px]">{{ layerHitText({ ...result, ruleIndex: result.layer === 'device' ? (result.layerIndex ?? -1) : -1 }) }}</span>
        </a-descriptions-item>
      </a-descriptions>
    </template>

    <template v-else-if="result?.ok">
      <div class="flex items-center gap-2 mb-3 color-ant-success font-500">
        <CheckCircleFilled />
        <span>连接正常，可以上网</span>
      </div>
      <a-descriptions :column="1" size="small">
        <a-descriptions-item label="出口 IP">
          <span class="mono">{{ result.exitIp || '—' }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="地区">
          {{ place }}<span v-if="result.colo" class="color-ant-text-tertiary text-[12px] ml-1">机房 {{ result.colo }}</span>
        </a-descriptions-item>
        <a-descriptions-item label="耗时">
          <span class="mono">{{ result.latencyMs }} ms</span>
        </a-descriptions-item>
        <a-descriptions-item label="走的出口">
          <OutboundTag :value="result.outbound" />
        </a-descriptions-item>
        <a-descriptions-item v-if="result.layer" label="由谁决定">
          <span class="text-[12.5px]">{{ layerHitText({ ...result, ruleIndex: result.layer === 'device' ? (result.layerIndex ?? -1) : -1 }) }}</span>
        </a-descriptions-item>
        <a-descriptions-item v-if="result.reason" label="原因">
          <span class="text-[12.5px]">{{ result.reason }}</span>
        </a-descriptions-item>
      </a-descriptions>
    </template>

    <template v-else>
      <div class="flex items-start gap-2 mb-2 color-ant-error">
        <CloseCircleFilled class="mt-1" />
        <div class="min-w-0">
          <div class="font-500">
            {{ failure ? '检测失败' : isGatewayResult ? (/未开启|未生效/.test(result?.error ?? '') ? '旁路由还没生效' : '还没收到这台设备的流量') : '连接失败' }}
          </div>
          <div class="text-[12.5px] break-all">
            {{ failure?.message ?? result?.error }}
          </div>
        </div>
      </div>
      <div v-if="result && !result.ok" class="text-[12.5px] color-ant-text-secondary mb-2 flex flex-wrap items-center gap-1">
        <span>{{ isGatewayResult ? '收到流量后会走的出口：' : '检测时走的出口：' }}</span>
        <OutboundTag :value="result.outbound" />
        <span v-if="result.reason" class="color-ant-text-tertiary">（{{ result.reason }}）</span>
      </div>
      <div class="text-[13px] font-500 mb-1">
        可以这样试试：
      </div>
      <ul class="m-0 pl-5 text-[13px] leading-6">
        <li v-for="(sg, i) in suggestions" :key="i">
          {{ sg.text }}
          <RouterLink v-if="LINKS[sg.action]" :to="LINKS[sg.action]!.to" class="ml-1">
            {{ LINKS[sg.action]!.text }}
          </RouterLink>
        </li>
      </ul>
    </template>
  </a-card>
</template>
