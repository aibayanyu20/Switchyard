<script setup lang="ts">
import type { OutboundRef, ProfileGroup, SelectPick } from '@/api/types'
import type { GroupLookup } from '@/utils/profileGroups'
import { computed } from 'vue'
import { useNodesStore } from '@/stores/nodes'
import { pickOptionLabel, pickOptions, pickState } from '@/utils/deviceProfile'
import { memberLabel } from '@/utils/profileGroups'

/**
 * v0.32 「这台设备用哪个」 under a 手动选择 group of a device-private 规则方案: a device cannot switch
 * groups in a client app, it uses the first member that has a node. Choosing one moves it first
 * (an ordinary unsaved change of the group).
 */
const props = defineProps<{
  /** the draft group */
  group: ProfileGroup
  /** the saved picks of this group (undefined: not loaded, or the group is not saved yet) */
  pick?: SelectPick
  /** the picks of the profile are loaded (pick undefined then = a group not saved yet) */
  loaded?: boolean
  /** loading the picks failed */
  failed?: boolean
  lookup: GroupLookup
  disabled?: boolean
}>()
const emit = defineEmits<{ pick: [member: string], retry: [] }>()

const nodes = useNodesStore()
const candidates = computed(() => props.pick?.candidates ?? [])
const options = computed(() => pickOptions(props.group, candidates.value).map((o) => {
  const { label, disabled } = pickOptionLabel(o, memberLabel(o.value, props.lookup).label, (r: OutboundRef) => nodes.label(r))
  return { value: o.value, label, disabled }
}))
const state = computed(() => pickState(props.group, candidates.value))
const value = computed(() => state.value.member)
/** 「「美国 01」已停用」 / 「「分组：美国」里的节点都已停用」 */
const stoppedText = computed(() => {
  const v = value.value
  if (v === undefined)
    return ''
  const n = /^node:(\d+)$/.exec(v) ? props.lookup.node?.(Number(v.slice(5))) : undefined
  return n ? `「${n.name}」已停用` : `「${memberLabel(v, props.lookup).label}」里的节点都已停用`
})

function onChange(v: unknown) {
  const m = String(v)
  if (m && m !== props.group.members[0])
    emit('pick', m)
}
</script>

<template>
  <div class="sy-dps" @click.stop>
    <span class="sy-dps-label text-body-sm">这台设备用</span>
    <span v-if="failed" class="text-caption sy-dps-warn">
      没读到这台设备现在用哪个
      <a class="ml-1" role="button" tabindex="0" @click="emit('retry')" @keydown.enter="emit('retry')">重试</a>
    </span>
    <span v-else-if="!loaded" class="text-caption text-sy-faint">读取中…</span>
    <template v-else-if="pick">
      <a-select
        :value="value"
        :options="options"
        :disabled="disabled || !options.length"
        :placeholder="options.length ? '没有能用的成员，这台设备会拦截' : '分组里还没有成员'"
        size="small"
        class="sy-dps-select"
        :popup-match-select-width="false"
        :aria-label="`这台设备用「${group.name || '未命名分组'}」里的哪个`"
        @change="onChange"
      />
      <div v-if="state.stopped" class="sy-dps-warn text-caption" role="status">
        {{ stoppedText }}，但这台设备仍会走它（为了不暴露真实 IP，不会改成直连）。想换就在这里选别的，或去「节点」里启用。
      </div>
    </template>
    <span v-else class="text-caption text-sy-faint">保存后可以在这里选</span>
  </div>
</template>

<style scoped>
.sy-dps {
  grid-column: 1 / -1;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 8px;
  padding: 6px 8px 0 24px;
  border-top: 1px dashed var(--sy-line);
}
.sy-dps-label { color: var(--sy-muted); white-space: nowrap; }
.sy-dps-select { flex: 1 1 220px; min-width: 0; max-width: 420px; }
.sy-dps-warn { flex: 1 1 100%; color: var(--sy-warn); }
</style>
