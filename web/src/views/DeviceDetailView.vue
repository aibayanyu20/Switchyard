<script setup lang="ts">
import type { ExplainResult, OutboundRef, Rule } from '@/api/types'
import { computed, nextTick, ref, toRef, watch } from 'vue'
import { onBeforeRouteLeave, useRoute } from 'vue-router'
import AccessCard from '@/components/device/AccessCard.vue'
import ConnectGuide from '@/components/device/ConnectGuide.vue'
import DefaultOutboundCard from '@/components/device/DefaultOutboundCard.vue'
import DeviceCheck from '@/components/device/DeviceCheck.vue'
import DeviceHeader from '@/components/device/DeviceHeader.vue'
import GatewayAccessCard from '@/components/device/GatewayAccessCard.vue'
import EffectiveRules from '@/components/device/EffectiveRules.vue'
import InheritRulesCard from '@/components/device/InheritRulesCard.vue'
import RuleEditor from '@/components/device/RuleEditor.vue'
import RuleTester from '@/components/device/RuleTester.vue'
import DeviceFormModal from '@/components/devices/DeviceFormModal.vue'
import GatewayGuide from '@/components/gateway/GatewayGuide.vue'
import DeviceRouteMap from '@/components/topology/DeviceRouteMap.vue'
import { useAction } from '@/composables/useAsync'
import { useDevice } from '@/composables/useDevice'
import { hasProxyAccess, isGatewayIdentified, parseSourceIp } from '@/utils/gateway'
import { deviceHighlightIndex } from '@/utils/layers'

const props = defineProps<{ id: number }>()
const { device, loading, notFound, set, update, saveRules, regeneratePassword } = useDevice(toRef(props, 'id'))

const editOpen = ref(false)
const proxy = computed(() => !!device.value && hasProxyAccess(device.value))
const viaGateway = computed(() => !!device.value && (device.value.access === 'gateway' || isGatewayIdentified(device.value)))
/** first plain IPv4 identifier, for the per-OS commands */
const clientIp = computed(() => {
  for (const s of device.value?.sourceIps ?? []) {
    const p = parseSourceIp(s)
    if (!('error' in p) && !p.prefix && p.family === 'ipv4')
      return p.value
  }
  return undefined
})
const rulesDirty = ref(false)
const explain = ref<ExplainResult | null>(null)

const toggleAction = useAction((enabled: boolean) => update({ enabled }))
const outboundAction = useAction((v: OutboundRef) => update({ defaultOutbound: v }))
const rulesAction = useAction(async (rules: Rule[]) => {
  await saveRules(rules)
  explain.value = null
})
const pwAction = useAction(regeneratePassword)
const inheritSaving = ref<'node' | 'global' | null>(null)
const inheritAction = useAction(async (patch: { inheritNodeRules?: boolean, inheritGlobalRules?: boolean }) => {
  inheritSaving.value = patch.inheritNodeRules !== undefined ? 'node' : 'global'
  try {
    await update(patch)
    explain.value = null
  }
  finally {
    inheritSaving.value = null
  }
})

/** device rule editor: only the device layer (or the default outbound) is highlighted */
const highlight = computed(() => {
  const r = explain.value
  return r ? { matched: deviceHighlightIndex(r), uncertain: r.uncertain ?? [] } : null
})
/** merged preview: effective indices (older servers without them: device layer only) */
const effectiveHighlight = computed(() => {
  const r = explain.value
  if (!r)
    return null
  if (r.effectiveIndex === undefined)
    return { matched: r.ruleIndex, uncertain: r.uncertain ?? [] }
  const matched = r.layer === 'default' ? -1 : r.effectiveIndex >= 0 ? r.effectiveIndex : null
  return { matched, uncertain: r.uncertainEffective ?? [] }
})
/** reload the merged preview when anything feeding it on this page was saved */
const effectiveVersion = computed(() => device.value ? `${device.value.updatedAt}|${device.value.defaultOutbound}|${device.value.inheritNodeRules}|${device.value.inheritGlobalRules}|${JSON.stringify(device.value.rules)}` : '')

// /devices/:id#connect (from the quick-start checklist) scrolls to the connection guide once loaded
const route = useRoute()
watch(() => [device.value?.id, route.hash] as const, async ([id, hash]) => {
  if (id === undefined || hash !== '#connect')
    return
  await nextTick()
  // give the cards above (rule editor, node list) a moment to reach their final height
  setTimeout(() => document.getElementById('connect')?.scrollIntoView({ behavior: 'smooth', block: 'start' }), 300)
}, { immediate: true })

onBeforeRouteLeave(() => {
  if (rulesDirty.value)
    return window.confirm('分流规则有未保存的修改，确定离开？')
  return true
})
</script>

<template>
  <a-breadcrumb class="mb-3" :items="[{ title: '设备', href: '/devices' }, { title: device?.name ?? '…' }]">
    <template #itemRender="{ route: item }">
      <router-link v-if="item.href" :to="item.href">
        {{ item.title }}
      </router-link>
      <span v-else>{{ item.title }}</span>
    </template>
  </a-breadcrumb>

  <a-result v-if="notFound" status="404" title="设备不存在" sub-title="它可能已被删除。">
    <template #extra>
      <router-link :to="{ name: 'devices' }">
        <a-button type="primary">
          返回设备列表
        </a-button>
      </router-link>
    </template>
  </a-result>
  <a-skeleton v-else-if="!device && loading" active />
  <div v-else-if="device" class="grid grid-cols-[minmax(0,1fr)] gap-4">
    <DeviceHeader :device="device" :toggling="toggleAction.pending.value" @edit="editOpen = true" @toggle="toggleAction.exec" />
    <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_420px]">
      <div class="grid gap-4 content-start min-w-0">
        <RuleEditor
          id="rules"
          :rules="device.rules ?? []"
          :default-outbound="device.defaultOutbound"
          :saving="rulesAction.pending.value"
          :highlight="highlight"
          @save="rulesAction.exec"
          @dirty-change="v => (rulesDirty = v)"
        />
        <RuleTester :device-id="device.id" :dirty="rulesDirty" @result="r => (explain = r)" />
        <DeviceRouteMap :device-id="device.id" :version="effectiveVersion" />
        <EffectiveRules :device-id="device.id" :version="effectiveVersion" :highlight="effectiveHighlight" :dirty="rulesDirty" />
      </div>
      <div class="grid gap-4 content-start min-w-0">
        <DeviceCheck :device-id="device.id" :gateway="!proxy" />
        <GatewayAccessCard v-if="viaGateway" :device="device" @edit="editOpen = true" />
        <AccessCard v-if="proxy" :device="device" :regenerating="pwAction.pending.value" @regenerate="pwAction.exec" />
        <DefaultOutboundCard :value="device.defaultOutbound" :saving="outboundAction.pending.value" @change="outboundAction.exec" />
        <InheritRulesCard :device="device" :saving="inheritSaving" @change="inheritAction.exec" />
      </div>
    </div>
    <ConnectGuide v-if="proxy" :device="device" />
    <GatewayGuide v-if="viaGateway" :id="proxy ? 'gateway-guide' : 'connect'" :client-ip="clientIp" />
    <DeviceFormModal v-model:open="editOpen" :device="device" @saved="set" />
  </div>
</template>
