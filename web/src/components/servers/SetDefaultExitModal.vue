<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { devicesApi } from '@/api'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { deviceInput } from '@/utils/device'
import { feedback } from '@/utils/feedback'

/** 设为设备默认出口: pick one of the generated nodes and the devices that should exit through it. */
const props = defineProps<{ nodeIds: number[] }>()
const open = defineModel<boolean>('open', { required: true })

const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const nodeId = ref<number | undefined>()
const picked = ref<number[]>([])
const saving = ref(false)

watch(open, (o) => {
  if (!o)
    return
  void devicesStore.ensure()
  void nodesStore.ensure()
  // fastest generated node first
  const cands = props.nodeIds.map(id => nodesStore.nodes.find(n => n.id === id)).filter(n => !!n)
  const best = [...cands].sort((a, b) => ((a.latencyMs ?? 1e9) < 0 ? 1e9 : (a.latencyMs ?? 1e9)) - ((b.latencyMs ?? 1e9) < 0 ? 1e9 : (b.latencyMs ?? 1e9)))[0]
  nodeId.value = best?.id ?? props.nodeIds[0]
  picked.value = []
}, { immediate: true })

const nodeOptions = computed(() => props.nodeIds.map((id) => {
  const n = nodesStore.nodes.find(x => x.id === id)
  return { value: id, label: n ? `${n.name}${typeof n.latencyMs === 'number' && n.latencyMs >= 0 ? `（${n.latencyMs} ms）` : ''}` : `#${id}` }
}))
const devices = computed(() => devicesStore.devices)
const allPicked = computed(() => devices.value.length > 0 && picked.value.length === devices.value.length)

function toggleAll(on: boolean) {
  picked.value = on ? devices.value.map(d => d.id) : []
}

async function apply() {
  if (!nodeId.value || !picked.value.length)
    return
  saving.value = true
  let ok = 0
  const ref = `node:${nodeId.value}` as const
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
    open.value = false
  }
}
</script>

<template>
  <a-modal
    v-model:open="open"
    title="设为设备默认出口"
    ok-text="应用"
    :confirm-loading="saving"
    :ok-button-props="{ disabled: !nodeId || !picked.length }"
    destroy-on-hidden
    @ok="apply"
  >
    <div class="grid gap-4">
      <a-form layout="vertical" class="mb-0!">
        <a-form-item label="出口节点" class="mb-0!">
          <a-select v-model:value="nodeId" :options="nodeOptions" />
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
    </div>
  </a-modal>
</template>
