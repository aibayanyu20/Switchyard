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
}>(), { activeOnly: false })

const nodesStore = useNodesStore()
const failover = useFailoverStatus()
const label = (r: OutboundRef) => nodesStore.label(r)

const count = computed(() => (props.primary && props.backups?.length ? backupsBadge(props.backups) : ''))
const chain = computed(() => (props.primary && props.backups?.length ? backupChain(props.primary, props.backups, label) : ''))
const badge = computed(() => failoverBadge(failover.lookup(props.primary, props.backups), label))
</script>

<template>
  <span v-if="(count && !activeOnly) || badge" class="sy-fot">
    <a-tooltip v-if="count && !activeOnly" :title="`${chain}（主节点不可用时按顺序切换，恢复后自动切回）`">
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
