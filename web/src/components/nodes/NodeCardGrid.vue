<script setup lang="ts">
import type { Node } from '@/api/types'
import NodeCard from './NodeCard.vue'

defineProps<{
  nodes: Node[]
  usage: Map<number, string[]>
  testing: Set<number>
  busyId: number | null
  now: number
  /** 显示高级功能 is on (rules menu shows for every node; else only for nodes that have rules) */
  advanced?: boolean
}>()
const selected = defineModel<number[]>('selected', { required: true })
const emit = defineEmits<{
  edit: [node: Node]
  remove: [node: Node]
  toggle: [node: Node, enabled: boolean]
  test: [node: Node]
  copy: [node: Node]
  rules: [node: Node]
}>()

function setSelected(id: number, on: boolean) {
  const rest = selected.value.filter(x => x !== id)
  selected.value = on ? [...rest, id] : rest
}
</script>

<template>
  <div class="sy-card-grid">
    <NodeCard
      v-for="n in nodes"
      :key="n.id"
      :selected="selected.includes(n.id)"
      :node="n"
      :used-by="usage.get(n.id) ?? []"
      :testing="testing.has(n.id)"
      :busy="busyId === n.id"
      :now="now"
      :show-rules="advanced || !!n.rules?.length"
      @update:selected="v => setSelected(n.id, v)"
      @edit="emit('edit', n)"
      @remove="emit('remove', n)"
      @toggle="v => emit('toggle', n, v)"
      @test="emit('test', n)"
      @copy="emit('copy', n)"
      @rules="emit('rules', n)"
    />
  </div>
</template>
