<script setup lang="ts">
import type { Device, DeviceActivity } from '@/api/types'
import DeviceCard from './DeviceCard.vue'

/** Responsive device cards: 1 / 2 / 3 columns at 0 / 900 / 1400px. */
defineProps<{
  devices: Device[]
  activityOf: (username: string) => DeviceActivity | undefined
  busyId: number | null
  now: number
}>()
const emit = defineEmits<{
  edit: [device: Device]
  remove: [device: Device]
  toggle: [device: Device, enabled: boolean]
}>()
</script>

<template>
  <div class="sy-card-grid">
    <DeviceCard
      v-for="d in devices"
      :key="d.id"
      :device="d"
      :activity="activityOf(d.username)"
      :busy="busyId === d.id"
      :now="now"
      @edit="emit('edit', d)"
      @remove="emit('remove', d)"
      @toggle="v => emit('toggle', d, v)"
    />
  </div>
</template>
