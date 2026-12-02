<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { computed } from 'vue'
import { useFailoverStatus } from '@/composables/useFailoverStatus'
import { useNodesStore } from '@/stores/nodes'
import { backupChain, backupsBadge, failoverBadge } from '@/utils/failover'

/**
 * v0.16 备用节点 tags next to an exit: 「+N 备用」 (tooltip 主：A → 备用1：B …) and, when the
 * exit has failed over, 「当前使用：备用1 · B」 (orange) / 「全部不可用（仍走主节点）」 (red).
 * Renders nothing without backups, so lists without 备用节点 look exactly as before.
 */
const props = withDefaults(defineProps<{
  primary: OutboundRef | null | undefined
  backups: readonly OutboundRef[] | null | undefined
  /** only the failed-over tag (headers / compact rows) */
  activeOnly?: boolean
  /** v0.20: the fastest member is used, not the first healthy one */
  fastest?: boolean
}>(), { activeOnly: false, fastest: false })

const nodesStore = useNodesStore()
const failover = useFailoverStatus()
const label = (r: OutboundRef) => nodesStore.label(r)

const status = computed(() => failover.lookup(props.primary, props.backups, props.fastest))
const count = computed(() => {
  if (!props.primary || !props.backups?.length)
    return ''
  return props.fastest ? `${props.backups.length + 1} 个里选最快` : backupsBadge(props.backups)
})
const tip = computed(() => {
  if (!props.primary || !props.backups?.length)
    return ''
  if (!props.fastest)
    return `${backupChain(props.primary, props.backups, label)}（主节点不可用时按顺序切换，恢复后自动切回）`
  const now = status.value?.active ? `，现在用 ${label(status.value.active)}` : ''
  return `在 ${[props.primary, ...props.backups].map(label).join('、')} 里自动用延迟最低的${now}`
})
const badge = computed(() => failoverBadge(status.value, label))
</script>

<template>
  <span v-if="(count && !activeOnly) || badge" class="sy-fot">
    <a-tooltip v-if="count && !activeOnly" :title="tip">
      <span class="sy-fot-tag sy-chip-accent" tabindex="0">{{ count }}</span>
    </a-tooltip>
    <a-tooltip v-if="badge" :title="badge.title">
      <span class="sy-fot-tag" :class="badge.tone === 'bad' ? 'sy-chip-bad' : 'sy-chip-warn'" tabindex="0" role="status">{{ badge.text }}</span>
    </a-tooltip>
  </span>
</template>

<style scoped>
.sy-fot {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.sy-fot-tag {
  display: inline-flex;
  align-items: center;
  max-width: 100%;
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  font-size: 12px;
  line-height: 18px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
</style>
