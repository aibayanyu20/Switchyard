<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import { ThunderboltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import OverflowChips from '@/components/common/OverflowChips.vue'
import ResourceCard from '@/components/common/ResourceCard.vue'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { checkText, deviceCardState, relativeTime, ruleCountText, ruleSummaries } from '@/utils/cards'
import { formatTime, latencyText } from '@/utils/format'
import { deviceSubtitle } from '@/utils/gateway'
import { inheritedCounts, inheritedTitle } from '@/utils/layers'
import { refNodeId } from '@/utils/outbound'

const props = defineProps<{
  device: Device
  activity: DeviceActivity | undefined
  activityAvailable: boolean
  checking: boolean
  busy: boolean
  now: number
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  edit: []
  remove: []
  toggle: [enabled: boolean]
  check: []
}>()

const router = useRouter()
const nodesStore = useNodesStore()

const state = computed(() => deviceCardState(props.device, props.activity, props.activityAvailable))

const lastSeen = computed(() => {
  if (!props.activityAvailable)
    return ''
  if (props.activity?.connections)
    return '正在使用'
  const rel = relativeTime(props.activity?.lastSeen, props.now)
  return rel ? `${rel}活跃` : '从未连接'
})

const outbound = computed(() => {
  const ref = props.device.defaultOutbound
  if (ref === 'direct')
    return { text: '直连', cls: '' }
  if (ref === 'block')
    return { text: '拦截', cls: 'sy-chip-bad' }
  const id = refNodeId(ref)
  const n = nodesStore.nodes.find(x => x.id === id)
  if (!n)
    return { text: nodesStore.label(ref), cls: 'sy-chip-bad' }
  const lat = n.latencyMs === null ? '' : ` · ${latencyText(n.latencyMs)}`
  return { text: `${n.name}${lat}`, cls: n.enabled ? 'sy-chip-accent' : 'sy-chip-warn' }
})

const rules = computed(() => ruleSummaries(props.device.rules, nodesStore.label))
const ruleCount = computed(() => ruleCountText(props.device.rules))
const globalStore = useGlobalRulesStore()
const inherited = computed(() => inheritedCounts(props.device, nodesStore.nodes, globalStore.rules))
const inheritedTotal = computed(() => inherited.value.node + inherited.value.global)
const check = computed(() => props.device.lastCheck)
const checkedAt = computed(() => relativeTime(check.value?.checkedAt, props.now))

/**
 * The router has no scrollBehavior, so the list's scroll offset would carry over to the
 * detail page. Start it at the top: the rule editor is the first card there, and the
 * detail page itself scrolls down to the guide for '#connect'.
 */
async function open(hash: string) {
  const failure = await router.push({ name: 'device', params: { id: props.device.id }, hash })
  if (!failure)
    window.scrollTo({ top: 0 })
}
</script>

<template>
  <ResourceCard
    v-model:selected="selected"
    :title="device.name"
    :status="state.status"
    :pill="state.pill"
    :subtitle="deviceSubtitle(device)"
    :meta-right="lastSeen"
    :meta-title="activity?.lastSeen ? `最后活跃 ${formatTime(activity.lastSeen)}` : undefined"
    :muted="!device.enabled"
  >
    <template #title>
      <router-link :to="{ name: 'device', params: { id: device.id } }" class="sy-dc-name">
        {{ device.name }}
      </router-link>
    </template>
    <template #tags>
      <span class="sy-chip" :class="outbound.cls" :title="`默认出口：${outbound.text}`">出口 {{ outbound.text }}</span>
      <span class="sy-chip">{{ ruleCount }}</span>
      <span v-if="inheritedTotal" class="sy-chip sy-chip-signal" :title="`继承：${inheritedTitle(inherited)}`">+ 继承 {{ inheritedTotal }} 条</span>
      <span v-if="activity?.connections" class="sy-chip sy-chip-ok">当前 {{ activity.connections }} 个连接</span>
      <span v-if="device.note" class="sy-chip" :title="device.note">{{ device.note }}</span>
    </template>
    <template #panel>
      <div>
        <div class="text-[12.5px] color-ant-text-secondary mb-1.5">
          生效规则（{{ rules.length }}）
        </div>
        <OverflowChips :items="rules" :max="3" empty="没有规则，全部走默认出口" />
      </div>
      <div class="flex items-center gap-2 min-w-0">
        <a-spin v-if="checking" size="small" />
        <template v-else-if="check">
          <span class="sy-chip mono truncate" :class="check.ok ? 'sy-chip-ok' : 'sy-chip-bad'" :title="checkText(check)">{{ checkText(check) }}</span>
          <span class="text-[12px] color-ant-text-tertiary flex-none" :title="formatTime(check.checkedAt)">{{ checkedAt }}</span>
        </template>
        <span v-else class="sy-chip sy-chip-plain">未检测</span>
        <span class="flex-1" />
        <a-button type="link" size="small" class="px-0! flex-none" :disabled="checking || !device.enabled" @click="emit('check')">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          {{ check ? '重新检测' : '检测' }}
        </a-button>
      </div>
    </template>
    <template #footer>
      <a-button type="link" size="small" class="px-0!" @click="open('#connect')">
        {{ device.access === 'gateway' ? '设置网关' : '接入指南' }}
      </a-button>
      <a-button type="link" size="small" class="px-0!" @click="open('#rules')">
        规则
      </a-button>
      <a-button type="link" size="small" class="px-0!" @click="emit('edit')">
        编辑
      </a-button>
      <a-button type="link" size="small" class="px-0!" :loading="busy" @click="emit('toggle', !device.enabled)">
        {{ device.enabled ? '停用' : '启用' }}
      </a-button>
      <a-popconfirm :title="`删除设备「${device.name}」？`" description="该设备将无法再连接代理，旁路由流量会按陌生设备处理。" ok-text="删除" :ok-button-props="{ danger: true }" @confirm="emit('remove')">
        <a-button type="link" danger size="small" class="px-0!">
          删除
        </a-button>
      </a-popconfirm>
    </template>
  </ResourceCard>
</template>

<style scoped>
.sy-dc-name {
  color: inherit;
}
.sy-dc-name:hover {
  color: var(--sy-accent);
}
</style>
