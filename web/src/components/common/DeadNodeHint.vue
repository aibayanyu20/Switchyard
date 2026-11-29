<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { computed, ref } from 'vue'
import { nodesApi } from '@/api'
import { useNodesStore } from '@/stores/nodes'
import { nodeRef, pickFastestHealthy, refNodeId } from '@/utils/outbound'

/**
 * 「这个节点刚才测速超时」 warning with 换一个最快的 / 重新测速. Renders nothing unless the
 * selected outbound is a timed-out node. OutboundSelect shows it inline; narrow rows
 * (OutboundSelect compact) place it themselves at full width.
 */
const model = defineModel<OutboundRef | undefined>('value')

const store = useNodesStore()
const selectedNode = computed(() => {
  const id = model.value ? refNodeId(model.value) : null
  return id === null ? undefined : store.nodes.find(n => n.id === id)
})
const isDead = computed(() => !!selectedNode.value && selectedNode.value.latencyMs !== null && selectedNode.value.latencyMs < 0)

const fastest = computed(() => pickFastestHealthy(store.nodes))
const recommended = computed(() => fastest.value && !(fastest.value.latencyMs !== null && fastest.value.latencyMs < 0) ? nodeRef(fastest.value.id) : null)
const canSwitch = computed(() => !!recommended.value && recommended.value !== model.value)

const testing = ref(false)
async function retest() {
  const n = selectedNode.value
  if (!n)
    return
  testing.value = true
  try {
    const res = await nodesApi.latency([n.id])
    store.applyLatency(res.results ?? [])
  }
  catch {}
  finally {
    testing.value = false
  }
}

function switchFastest() {
  if (recommended.value)
    model.value = recommended.value
}
</script>

<template>
  <a-alert v-if="isDead" type="warning" show-icon class="sy-dnh" title="这个节点刚才测速超时，设备可能上不了网">
    <template #action>
      <span class="flex flex-wrap gap-2">
        <a-button v-if="canSwitch" size="small" type="primary" @click="switchFastest">换一个最快的</a-button>
        <a-button size="small" :loading="testing" @click="retest">重新测速</a-button>
      </span>
    </template>
  </a-alert>
</template>

<style scoped>
.sy-dnh {
  padding-block: 6px;
}
</style>
