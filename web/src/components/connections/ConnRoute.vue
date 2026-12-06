<script setup lang="ts">
import type { ConnRoute } from '@/api/types'
import { StopOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { routeView } from '@/utils/connections'
import { serverDetailLocation } from '@/utils/serverDetail'

/**
 * v0.32 the 线路 of a connection / request, like the 节点 page chips: the node (or server) name,
 * linked, with its 「经 X」 chip (accent); 「直连」 outlined, 「拦截」 red. Neutral otherwise: the
 * colour is only for meaning. One line; the name gives way (「…」), the chip keeps its width.
 */
const props = defineProps<{ route: ConnRoute }>()
const v = computed(() => routeView(props.route))
// a deleted node / server (「已删除的节点 #7」) has no page to go to
const to = computed(() => {
  if (props.route.missing)
    return null
  if (v.value.kind === 'node' && v.value.nodeId)
    return { name: 'nodes', query: { q: props.route.name } }
  if (v.value.kind === 'relay' && v.value.relayId)
    return serverDetailLocation(v.value.relayId)
  return null
})
// 拦截: the red is on the soft background and the icon; the text stays --sy-fg (red text on the
// soft red is below AA on the light theme), like the 节点 page warning chips
const CHIP = { accent: 'sy-chip-accent', plain: 'sy-chip-plain', bad: 'sy-cr-bad' } as const
</script>

<template>
  <span class="sy-cr" :title="v.tip">
    <RouterLink v-if="v.name && to" :to="to" class="sy-cr-name sy-cr-link">{{ v.name }}</RouterLink>
    <span v-else-if="v.name" class="sy-cr-name" :class="{ 'sy-cr-other': v.kind === 'other' }">{{ v.name }}</span>
    <span v-if="v.chip" class="sy-chip sy-cr-chip" :class="CHIP[v.chip.tone]"><StopOutlined v-if="v.chip.tone === 'bad'" class="sy-cr-i" aria-hidden="true" />{{ v.chip.text }}</span>
  </span>
</template>

<style scoped>
.sy-cr {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
  vertical-align: middle;
}
.sy-cr-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--sy-fg);
}
.sy-cr-link:hover { color: var(--sy-accent); }
.sy-cr-other { color: var(--sy-muted); }
/* the 「经 X」 chip gives way only after the name is down to a few characters */
.sy-cr-chip {
  flex: 0 1 auto;
  min-width: 48px;
  line-height: 20px;
}
.sy-cr-chip.sy-chip-plain { line-height: 18px; }
.sy-cr-bad { background: var(--sy-bad-soft); color: var(--sy-fg); }
.sy-cr-i { font-size: 12px; color: var(--sy-bad); }
</style>
