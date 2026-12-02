<script setup lang="ts">
import type { TopologyResponse } from '@/api/types'
import { computed } from 'vue'
import { LAYER_META } from '@/utils/layers'
import { formatFlow, topologyText } from '@/utils/topology'

/** Text version of the topology: one panel per client, then the outbounds. */
const props = defineProps<{
  data: TopologyResponse
  selected: string | null
  /** hide the 出口 section (device page) */
  hideOutbounds?: boolean
}>()
const emit = defineEmits<{ select: [id: string | null] }>()

const list = computed(() => topologyText(props.data))
const items = computed(() => list.value.map(i => ({ key: i.id, label: i.name })))
const byId = computed(() => new Map(list.value.map(i => [i.id, i])))
const active = computed(() => props.selected && byId.value.has(props.selected) ? [props.selected] : list.value.length === 1 ? [list.value[0]!.id] : [])

function onChange(keys: string[] | string) {
  const arr = Array.isArray(keys) ? keys : [keys]
  const next = arr.find(k => k !== props.selected) ?? null
  emit('select', next)
}
</script>

<template>
  <div class="grid gap-4 min-w-0 grid-cols-[minmax(0,1fr)]">
    <a-collapse :items="items" :active-key="active" accordion @change="onChange">
      <template #labelRender="{ item }">
        <span v-if="byId.get(String(item.key))" class="inline-flex flex-wrap items-center gap-x-2">
          <span class="font-500">{{ byId.get(String(item.key))!.name }}</span>
          <span class="color-ant-text-tertiary text-caption">· {{ byId.get(String(item.key))!.modeLabel }}</span>
          <span v-if="!byId.get(String(item.key))!.enabled" class="text-caption color-ant-text-tertiary">· 已停用</span>
          <span v-else-if="byId.get(String(item.key))!.stateText" class="text-caption color-ant-text-tertiary">· {{ byId.get(String(item.key))!.stateText }}</span>
          <span v-else-if="byId.get(String(item.key))!.online" class="text-caption lat-good">● 在线</span>
          <span v-else class="text-caption lat-none">● 离线</span>
        </span>
      </template>
      <template #contentRender="{ item }">
        <template v-if="byId.get(String(item.key))">
          <ol v-if="byId.get(String(item.key))!.steps.length" class="topo-steps">
            <li v-for="(s, i) in byId.get(String(item.key))!.steps" :key="i">
              <span class="sy-chip" :class="`sy-chip-${LAYER_META[s.layer].tone}`">{{ s.layer === 'default' ? '其余' : `${LAYER_META[s.layer].name} ${s.rules} 条` }}</span>
              <span class="color-ant-text-tertiary">→</span>
              <template v-if="s.via">
                <span class="sy-chip sy-chip-signal">经 {{ s.via }}</span>
                <span class="color-ant-text-tertiary">→</span>
              </template>
              <span :class="s.outbound === 'block' ? 'color-[var(--sy-bad)]' : ''">{{ s.label }}</span>
            </li>
          </ol>
          <div v-else class="text-body-sm color-ant-text-tertiary">
            {{ byId.get(String(item.key))!.enabled ? '跟随旁路由的「其他设备（默认策略）」' : '已停用：这台设备现在不能上网' }}
          </div>
          <div v-if="byId.get(String(item.key))!.live.length" class="mt-2 grid gap-1">
            <div class="text-caption color-ant-text-tertiary">
              正在走（约）
            </div>
            <div v-for="f in byId.get(String(item.key))!.live" :key="`${f.outbound}|${f.via}`" class="text-body-sm mono">
              {{ f.text }}
            </div>
          </div>
        </template>
      </template>
    </a-collapse>
    <div v-if="!hideOutbounds && data.outbounds.length" class="grid gap-1">
      <div class="text-body-sm font-500">
        出口
      </div>
      <button
        v-for="o in data.outbounds"
        :key="o.ref"
        type="button"
        class="topo-out-row"
        :class="{ 'is-active': selected === `out:${o.ref}` }"
        @click="emit('select', selected === `out:${o.ref}` ? null : `out:${o.ref}`)"
      >
        <span class="truncate" :class="o.missing ? 'color-[var(--sy-bad)]' : ''">{{ o.label }}</span>
        <span class="color-ant-text-tertiary text-caption shrink-0">{{ o.clients }} 台 · {{ formatFlow(o.totals) }}</span>
      </button>
    </div>
  </div>
</template>

<style scoped>
.topo-steps {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 6px;
  font-size: 13px;
}
.topo-steps li { display: flex; align-items: center; gap: 6px; min-width: 0; flex-wrap: wrap; }
.topo-out-row {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  font-size: 13px;
  text-align: left;
  cursor: pointer;
  min-width: 0;
}
.topo-out-row.is-active { border-color: var(--sy-signal); }
</style>
