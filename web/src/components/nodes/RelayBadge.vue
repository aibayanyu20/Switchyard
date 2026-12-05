<script setup lang="ts">
import { CloudServerOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { relayStatusMeta } from '@/utils/relay'

/**
 * "经由 {relay}" tag on node cards / rows. Tone follows the relay status. `server`: the node of
 * 我的服务器 (v0.30: the tip says the relay forwards to that server).
 */
const props = defineProps<{ relayId: number | null | undefined, server?: boolean }>()
const relays = useRelaysStore()
const relay = computed(() => relays.byId(props.relayId))
const meta = computed(() => relay.value ? relayStatusMeta(relay.value.status) : null)
const color = computed(() => {
  if (!relay.value)
    return 'error'
  if (!relay.value.enabled)
    return 'default'
  return relay.value.status === 'ready' ? 'blue' : meta.value!.color
})
const tip = computed(() => {
  const r = relay.value
  if (!r)
    return relays.loaded ? `中转机 #${props.relayId} 已不存在：经由它的连接会失败，不会改走直连` : ''
  if (r.status !== 'ready')
    return `中转机${meta.value!.label}：经由它的连接会失败，不会改走直连`
  return props.server ? `经 ${r.name}：先连 ${r.name}，再由它转到这台服务器` : `流量先到中转机「${r.name}」，再由它连到这个节点`
})
</script>

<template>
  <a-tooltip v-if="relayId" :title="tip">
    <a-tag :color="color" :bordered="false" class="m-0! inline-flex! items-center gap-1 max-w-full">
      <CloudServerOutlined />
      <span class="truncate">经由 {{ relay?.name ?? `#${relayId}` }}</span>
    </a-tag>
  </a-tooltip>
</template>
