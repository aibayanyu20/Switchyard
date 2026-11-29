<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'
import type { DeviceCheck, DeviceCheckResult } from '@/api/types'
import type { CheckRow, Suggestion, SuggestionAction } from '@/components/onboarding/onboarding'
import { CheckCircleFilled, CloseCircleFilled, LoadingOutlined, MinusCircleOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { computed, ref, shallowRef, watch } from 'vue'
import { ApiError } from '@/api'
import { http } from '@/api/http'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { checkErrorSuggestions, checkRows, checkSuggestions, countryName } from '@/components/onboarding/onboarding'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useGatewayStore } from '@/stores/gateway'
import { useNodesStore } from '@/stores/nodes'
import { useOnboardingStore } from '@/stores/onboarding'
import { useStatusStore } from '@/stores/status'
import { useUiStore } from '@/stores/ui'
import { relativeTime, toDeviceCheck } from '@/utils/cards'
import { formatTime } from '@/utils/format'
import { gatewayCheckSuggestions } from '@/utils/gateway'
import { layerHitText } from '@/utils/layers'
import { checkFreshness } from '@/utils/status'

/**
 * 检测连接 as a 3-row checklist: 服务器在运行 / 设备连得上 / 能访问外网. The server probes with
 * this device's own account; for 旁路由-only devices it reports whether its traffic arrived.
 */
const props = withDefaults(defineProps<{
  deviceId: number
  bordered?: boolean
  gateway?: boolean
  /** the stored last result (device.lastCheck), shown until a new check runs */
  last?: DeviceCheck | null
}>(), { bordered: false, gateway: false, last: null })
const emit = defineEmits<{ checked: [result: DeviceCheckResult], enable: [] }>()

const ui = useUiStore()
const gatewayStore = useGatewayStore()
const statusStore = useStatusStore()
const devicesStore = useDevicesStore()
const onboarding = useOnboardingStore()
const nodesStore = useNodesStore()
void nodesStore.ensure()
const now = useNow(30_000)

const running = ref(false)
const result = shallowRef<DeviceCheckResult | null>(null)
/** request-level failure (409 / 503 / network) */
const failure = shallowRef<{ status: number, message: string, suggestions: Suggestion[] } | null>(null)

watch(() => props.deviceId, () => {
  result.value = null
  failure.value = null
})

async function run() {
  running.value = true
  failure.value = null
  try {
    // silent: this card explains the failure itself
    const r = await http.post<DeviceCheckResult>(`/devices/${props.deviceId}/check`, undefined, { silent: true })
    result.value = r
    devicesStore.setCheck(props.deviceId, toDeviceCheck(r))
    if (r.ok)
      onboarding.markChecked()
    emit('checked', r)
  }
  catch (e) {
    result.value = null
    const err = e instanceof ApiError ? e : new ApiError(0, String(e))
    failure.value = { status: err.status, ...checkErrorSuggestions(err) }
  }
  finally {
    running.value = false
  }
}
defineExpose({ run })

const isGateway = computed(() => result.value?.mode === 'gateway' || (!result.value && props.gateway))
const suggestions = computed<Suggestion[]>(() => {
  if (failure.value)
    return failure.value.suggestions
  const r = result.value
  if (r && !r.ok)
    return r.mode === 'gateway' ? gatewayCheckSuggestions(r.error, gatewayStore.serverIp) : checkSuggestions(r)
  return []
})

const exitText = computed(() => {
  const r = result.value
  if (!r?.ok)
    return ''
  if (r.mode === 'gateway')
    return `走 ${nodesStore.label(r.outbound)}`
  const place = r.location ? countryName(r.location) : ''
  return [r.exitIp ? `出口 ${r.exitIp}` : '', place].filter(Boolean).join(' · ')
})
const rows = computed<CheckRow[]>(() => checkRows({
  result: result.value,
  failure: failure.value,
  suggestions: suggestions.value,
  gateway: props.gateway,
  exitText: exitText.value,
}))
const ROW_LABEL_GW: Record<string, string> = { device: '收到了设备的流量' }

// ---- the stored result, until this session runs a check ----
const lastAppliedAt = computed(() => {
  const v = statusStore.lastVersion
  return v && v.status === 'applied' ? v.createdAt : null
})
const lastState = computed(() => {
  const c = props.last
  if (!c || result.value || failure.value)
    return null
  const fresh = checkFreshness(c, lastAppliedAt.value, now.value) === 'fresh'
  return { ok: c.ok, fresh, when: relativeTime(c.checkedAt, now.value) || formatTime(c.checkedAt), error: c.error }
})

const ACTIONS: Partial<Record<SuggestionAction, { to?: RouteLocationRaw, text: string }>> = {
  latency: { to: '/nodes', text: '去测速' },
  nodes: { text: '导入节点' },
  overview: { to: '/', text: '查看运行状态' },
  settings: { to: { path: '/system', query: { tab: 'advanced', focus: 'exitCheckUrl' } }, text: '打开设置' },
  gateway: { to: '/gateway', text: '打开旁路由' },
  rules: { to: { query: { tab: 'route' } }, text: '改上网方式' },
  enable: { text: '启用设备' },
}
function act(a: SuggestionAction) {
  if (a === 'nodes')
    ui.openAddNode('paste')
  else if (a === 'enable')
    emit('enable')
}
</script>

<template>
  <SectionCard :title="isGateway ? '检测旁路由流量' : '检测连接'">
    <template #extra>
      <a-button type="primary" :loading="running" @click="run">
        <template #icon>
          <ThunderboltOutlined />
        </template>
        {{ result || failure || last ? '重新检测' : '检测连接' }}
      </a-button>
    </template>

    <div v-if="lastState" class="text-body-sm sy-dc-last" :class="{ 'sy-dc-last--stale': !lastState.fresh }">
      <template v-if="lastState.fresh">
        上次检测：{{ lastState.ok ? '正常' : '失败' }} · {{ lastState.when }}
      </template>
      <template v-else>
        检测结果已过期 ·
        <a-button type="link" size="small" class="sy-dc-link" @click="run">
          重新检测
        </a-button>
      </template>
    </div>
    <p v-else-if="!result && !failure && !running" class="text-body-sm sy-dc-intro">
      <template v-if="gateway">
        先在设备上随便打开一个网页，再点检测：看看最近有没有收到它经旁路由过来的流量。
      </template>
      <template v-else>
        服务器会用这台设备的账号试着上一次网，告诉你出口 IP 和地区。
      </template>
    </p>

    <ol class="sy-dc-rows" :aria-busy="running">
      <li v-for="r in rows" :key="r.key" class="sy-dc-row" :class="`sy-dc-row--${running ? 'busy' : r.state}`">
        <span class="sy-dc-icon" aria-hidden="true">
          <LoadingOutlined v-if="running" />
          <CheckCircleFilled v-else-if="r.state === 'ok'" />
          <CloseCircleFilled v-else-if="r.state === 'bad'" />
          <MinusCircleOutlined v-else />
        </span>
        <div class="min-w-0 flex-1">
          <div class="sy-dc-label">
            {{ isGateway && ROW_LABEL_GW[r.key] && r.state !== 'idle' ? ROW_LABEL_GW[r.key] : r.label }}
          </div>
          <template v-if="r.state === 'bad' && !running">
            <div class="text-body-sm sy-dc-detail">
              {{ r.detail }}
            </div>
            <div v-if="r.action && ACTIONS[r.action]" class="mt-1">
              <RouterLink v-if="ACTIONS[r.action]!.to" :to="ACTIONS[r.action]!.to!" class="text-body-sm">
                {{ ACTIONS[r.action]!.text }}
              </RouterLink>
              <a-button v-else size="small" @click="act(r.action)">
                {{ ACTIONS[r.action]!.text }}
              </a-button>
            </div>
          </template>
        </div>
      </li>
    </ol>

    <details v-if="(result || failure) && !running" class="sy-dc-more">
      <summary class="text-caption">
        检测细节
      </summary>
      <dl class="sy-dc-facts text-body-sm">
        <template v-if="failure">
          <dt>错误</dt>
          <dd class="sy-break">
            {{ failure.message }}
          </dd>
        </template>
        <template v-if="result">
          <template v-if="result.error">
            <dt>错误</dt>
            <dd class="sy-break">
              {{ result.error }}
            </dd>
          </template>
          <template v-if="result.exitIp">
            <dt>出口 IP</dt>
            <dd class="mono">
              {{ result.exitIp }}
            </dd>
          </template>
          <template v-if="result.colo">
            <dt>机房</dt>
            <dd>{{ result.colo }}</dd>
          </template>
          <template v-if="result.mode !== 'gateway' && result.ok">
            <dt>耗时</dt>
            <dd class="mono">
              {{ result.latencyMs }} ms
            </dd>
          </template>
          <template v-if="result.mode === 'gateway'">
            <dt>最后收到</dt>
            <dd>{{ formatTime(result.lastSeen) }}</dd>
          </template>
          <dt>走的出口</dt>
          <dd><OutboundTag :value="result.outbound" /></dd>
          <template v-if="result.layer">
            <dt>由谁决定</dt>
            <dd>{{ layerHitText({ ...result, ruleIndex: result.layer === 'device' ? (result.layerIndex ?? -1) : -1 }) }}</dd>
          </template>
        </template>
      </dl>
    </details>
  </SectionCard>
</template>

<style scoped>
.sy-dc-intro {
  margin: 0 0 12px;
  color: var(--sy-muted);
}
.sy-dc-last {
  margin-bottom: 12px;
  color: var(--sy-ok);
}
.sy-dc-last--stale {
  color: var(--sy-faint);
}
.sy-dc-link {
  height: auto;
  padding: 0;
  font-size: inherit;
}
.sy-dc-rows {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}
.sy-dc-row {
  display: flex;
  gap: 10px;
  padding: 8px 12px;
  border-radius: var(--sy-radius-md);
}
.sy-dc-icon {
  flex: none;
  line-height: 22px;
  font-size: 16px;
  color: var(--sy-faint);
}
.sy-dc-row--ok .sy-dc-icon {
  color: var(--sy-ok);
}
.sy-dc-row--bad {
  background: var(--sy-bad-soft);
}
.sy-dc-row--bad .sy-dc-icon {
  color: var(--sy-bad);
}
.sy-dc-row--busy .sy-dc-icon {
  color: var(--sy-accent);
}
.sy-dc-label {
  line-height: 22px;
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-dc-row--idle .sy-dc-label {
  color: var(--sy-muted);
}
.sy-dc-row--bad .sy-dc-label {
  font-weight: 500;
}
.sy-dc-detail {
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-dc-more {
  margin-top: 12px;
}
.sy-dc-more summary {
  cursor: pointer;
  color: var(--sy-muted);
}
.sy-dc-facts {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 6px 16px;
  margin: 8px 0 0;
}
.sy-dc-facts dt {
  color: var(--sy-faint);
}
.sy-dc-facts dd {
  margin: 0;
}
</style>
