<script setup lang="ts">
import type { Node } from '@/api/types'
import { EllipsisOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import OverflowChips from '@/components/common/OverflowChips.vue'
import ResourceCard from '@/components/common/ResourceCard.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useRelaysStore } from '@/stores/relays'
import { relativeTime } from '@/utils/cards'
import { confirm } from '@/utils/feedback'
import { formatTime, hostPort } from '@/utils/format'
import NodeTags from './NodeTags.vue'
import RelayBadge from './RelayBadge.vue'

/** One node: protocol chips, one LatencyBadge, who uses it, and a ⋯ menu (v0.8; no red border). */
const props = defineProps<{
  node: Node
  /** names of devices using this node */
  usedBy: string[]
  testing: boolean
  busy: boolean
  /** re-render tick for relative times */
  now: number
  /** show 「本节点专属规则（高级）」 */
  showRules?: boolean
}>()
const selected = defineModel<boolean>('selected', { default: false })
const emit = defineEmits<{
  edit: []
  remove: []
  toggle: [enabled: boolean]
  test: []
  copy: []
  rules: []
}>()

const relays = useRelaysStore()
const latencyTip = computed(() => {
  const at = props.node.latencyAt ? `测于 ${formatTime(props.node.latencyAt)}` : '还没有测速'
  return props.node.relayId && props.node.latencyAt ? `${at}（经中转机 ${relays.byId(props.node.relayId)?.name ?? `#${props.node.relayId}`} 测得）` : at
})
const testedAt = computed(() => relativeTime(props.node.latencyAt, props.now))
const ruleCount = computed(() => (props.node.rules ?? []).length)

const menuItems = computed(() => [
  { key: 'edit', label: '编辑' },
  { key: 'test', label: '测速', disabled: props.testing || !props.node.enabled },
  { key: 'copy', label: '复制链接', disabled: !props.node.shareLink },
  ...(props.showRules ? [{ key: 'rules', label: ruleCount.value ? `本节点专属规则（${ruleCount.value} 条）` : '本节点专属规则（高级）' }] : []),
  { key: 'toggle', label: props.node.enabled ? '停用' : '启用' },
  { type: 'divider' as const },
  { key: 'remove', label: '删除', danger: true },
])

async function onMenu({ key }: { key: string | number }) {
  switch (key) {
    case 'edit':
      return emit('edit')
    case 'test':
      return emit('test')
    case 'copy':
      return emit('copy')
    case 'rules':
      return emit('rules')
    case 'toggle':
      return emit('toggle', !props.node.enabled)
    case 'remove': {
      const ok = await confirm({
        title: `删除节点「${props.node.name}」？`,
        content: props.usedBy.length ? `正被「${props.usedBy.join('、')}」使用，需先改掉它们的出口或规则，否则删除会失败。` : '删除后不能恢复。',
        okText: '删除',
        danger: true,
      })
      if (ok)
        emit('remove')
    }
  }
}
</script>

<template>
  <ResourceCard
    v-model:selected="selected"
    :title="node.name"
    :status="node.enabled ? 'ok' : 'off'"
    :pill="node.enabled ? undefined : '已停用'"
    :subtitle="hostPort(node.server, node.port)"
    :meta-right="testedAt ? `测于 ${testedAt}` : ''"
    :meta-title="node.latencyAt ? formatTime(node.latencyAt) : undefined"
    :muted="!node.enabled"
  >
    <template #tags>
      <NodeTags :node="node" />
      <RelayBadge v-if="node.relayId" :relay-id="node.relayId" />
      <button v-if="showRules && ruleCount" type="button" class="sy-chip sy-chip-signal sy-rules-chip" @click="emit('rules')">
        {{ ruleCount }} 条专属规则
      </button>
    </template>
    <template #panel>
      <div class="sy-row min-w-0">
        <a-tooltip :title="latencyTip">
          <span><LatencyBadge :ms="node.latencyMs" :testing="testing" /></span>
        </a-tooltip>
        <span class="flex-1" />
        <a-button type="link" size="small" class="px-0!" :disabled="testing || !node.enabled" @click="emit('test')">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          测速
        </a-button>
      </div>
      <div class="min-w-0">
        <div class="text-caption text-sy-faint mb-1">
          谁在用（{{ usedBy.length }}）
        </div>
        <OverflowChips :items="usedBy" :max="4" empty="还没有设备用它" />
      </div>
    </template>
    <template #footer>
      <a-button type="link" size="small" class="px-0!" @click="emit('edit')">
        编辑
      </a-button>
      <span class="flex-1" />
      <a-dropdown :menu="{ items: menuItems, onClick: onMenu }" :trigger="['click']" placement="bottomRight">
        <a-tooltip title="更多操作">
          <a-button type="text" size="small" aria-label="更多操作" :loading="busy">
            <template #icon>
              <EllipsisOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </a-dropdown>
    </template>
  </ResourceCard>
</template>

<style scoped>
.sy-rules-chip {
  cursor: pointer;
  border: none;
  font-family: inherit;
}
.sy-rules-chip:hover { filter: brightness(1.05); }
</style>
