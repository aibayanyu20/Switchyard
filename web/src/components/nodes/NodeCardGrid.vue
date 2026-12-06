<script setup lang="ts">
import type { Node } from '@/api/types'
import NodeCard from './NodeCard.vue'
import { shortNodeName } from './nodeUtils'

defineProps<{
  nodes: Node[]
  usage: Map<number, string[]>
  testing: Set<number>
  busyId: number | null
  now: number
  /** 显示高级功能 is on (rules menu shows for every node; else only for nodes that have rules) */
  advanced?: boolean
  /** grouped view: the group's label (tiles show the name without its 「<label> · 」) */
  groupLabel?: string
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

/** one empty list for every unused node (a new [] per render would re-render every tile) */
const NOBODY: string[] = []

function setSelected(id: number, on: boolean) {
  const rest = selected.value.filter(x => x !== id)
  selected.value = on ? [...rest, id] : rest
}
</script>

<template>
  <div class="nt-grid">
    <NodeCard
      v-for="n in nodes"
      :key="n.id"
      :selected="selected.includes(n.id)"
      :node="n"
      :used-by="usage.get(n.id) ?? NOBODY"
      :testing="testing.has(n.id)"
      :busy="busyId === n.id"
      :now="now"
      :show-rules="advanced || !!n.rules?.length"
      :short-name="groupLabel ? shortNodeName(n.name, groupLabel) : undefined"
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

<style scoped>
/* compact tiles: 2 columns on a laptop, more on wide screens, 1 on phones. Every tile has the
   same fixed height (NodeCard), so the rows never stretch one tile's content apart. */
.nt-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(260px, 1fr));
  align-items: start;
  gap: 8px;
}
</style>
