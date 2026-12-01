<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { devicesApi } from '@/api'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { deviceInput } from '@/utils/device'
import { feedback } from '@/utils/feedback'
import { fastestNodeId } from '@/utils/subscriberForm'

/**
 * 设为设备默认出口 body (v0.18): pick one of the generated nodes and the devices that should exit
 * through it, with its own 应用 / 收起 buttons (shown inline on the add-server wizard's 完成 step).
 */
const props = defineProps<{ nodeIds: number[] }>()
const emit = defineEmits<{ done: [count: number], cancel: [] }>()

const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const nodeId = ref<number | undefined>()
const picked = ref<number[]>([])
const saving = ref(false)
/** the user chose a node themselves: do not re-pick the fastest after loading */
const userPicked = ref(false)

onMounted(async () => {
  void devicesStore.ensure()
  nodeId.value = fastestNodeId(props.nodeIds, nodesStore.nodes)
  try {
    await nodesStore.ensure()
  }
  catch {}
  // preselect the fastest once the node delays are known (unless the user already picked)
  if (!userPicked.value)
    nodeId.value = fastestNodeId(props.nodeIds, nodesStore.nodes)
})

const nodeOptions = computed(() => props.nodeIds.map((id) => {
  const n = nodesStore.nodes.find(x => x.id === id)
  return { value: id, label: n ? `${n.name}${typeof n.latencyMs === 'number' && n.latencyMs >= 0 ? `（${n.latencyMs} ms）` : ''}` : `#${id}` }
}))
const devices = computed(() => devicesStore.devices)
const allPicked = computed(() => devices.value.length > 0 && picked.value.length === devices.value.length)
const canApply = computed(() => !!nodeId.value && picked.value.length > 0)

function toggleAll(on: boolean) {
  picked.value = on ? devices.value.map(d => d.id) : []
}

/** applies; resolves the number of devices changed */
async function apply(): Promise<number> {
  const nid = nodeId.value
  if (!nid || !picked.value.length || saving.value)
    return 0
  saving.value = true
  let ok = 0
  const ref = `node:${nid}` as const
  for (const id of picked.value) {
    const d = devicesStore.devices.find(x => x.id === id)
    if (!d)
      continue
    try {
      const res = await devicesApi.update(d.id, deviceInput(d, { defaultOutbound: ref }))
      devicesStore.upsert(res.device)
      ok++
    }
    catch {}
  }
  saving.value = false
  if (ok) {
    feedback.message.success(`已把 ${ok} 台设备的默认出口改为「${nodesStore.label(ref)}」`)
    picked.value = []
    emit('done', ok)
  }
  return ok
}
</script>

<template>
  <div class="grid gap-4">
    <a-form layout="vertical" class="mb-0!">
      <a-form-item label="出口节点" class="mb-0!">
        <a-select v-model:value="nodeId" :options="nodeOptions" @change="userPicked = true" />
      </a-form-item>
    </a-form>
    <div>
      <div class="flex items-center justify-between mb-2">
        <span class="text-body-sm font-500">哪些设备走这个出口</span>
        <a-checkbox v-if="devices.length" :checked="allPicked" @change="(e: any) => toggleAll(!!e.target.checked)">
          全选
        </a-checkbox>
      </div>
      <a-empty v-if="!devices.length" description="还没有设备，先去「设备」页添加" />
      <a-checkbox-group v-else v-model:value="picked" class="grid! gap-2">
        <a-checkbox v-for="d in devices" :key="d.id" :value="d.id">
          <span>{{ d.name }}</span>
          <span class="text-caption text-sy-faint ml-2">现在：{{ nodesStore.label(d.defaultOutbound) }}</span>
        </a-checkbox>
      </a-checkbox-group>
    </div>
    <div class="flex flex-wrap justify-end gap-2">
      <a-button size="small" @click="emit('cancel')">
        收起
      </a-button>
      <a-button size="small" type="primary" :loading="saving" :disabled="!canApply" @click="apply">
        应用
      </a-button>
    </div>
  </div>
</template>
