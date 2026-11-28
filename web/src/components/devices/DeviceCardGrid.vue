<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import DeviceCard from './DeviceCard.vue'

defineProps<{
  devices: Device[]
  activityOf: (username: string) => DeviceActivity | undefined
  activityAvailable: boolean
  checking: Set<number>
  busyId: number | null
  now: number
}>()
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  edit: [device: Device]
  remove: [device: Device]
  toggle: [device: Device, enabled: boolean]
  check: [device: Device]
}>()

function setSelected(id: number, on: boolean) {
  const rest = selected.value.filter(x => x !== id)
  selected.value = on ? [...rest, id] : rest
}
</script>

<template>
  <div class="sy-card-grid">
    <DeviceCard
      v-for="d in devices"
      :key="d.id"
      :selected="selected.includes(d.id)"
      :device="d"
      :activity="activityOf(d.username)"
      :activity-available="activityAvailable"
      :checking="checking.has(d.id)"
      :busy="busyId === d.id"
      :now="now"
      @update:selected="v => setSelected(d.id, v)"
      @edit="emit('edit', d)"
      @remove="emit('remove', d)"
      @toggle="v => emit('toggle', d, v)"
      @check="emit('check', d)"
    />
  </div>
</template>
