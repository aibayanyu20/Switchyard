<script setup lang="ts">
import type { Node } from '@/api/types'
import { ThunderboltOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import OverflowChips from '@/components/common/OverflowChips.vue'
import ResourceCard from '@/components/common/ResourceCard.vue'
import { latencyTone, nodeCardState, protocolTone, relativeTime } from '@/utils/cards'
import { formatTime, hostPort, latencyText } from '@/utils/format'

const props = defineProps<{
  node: Node
  /** names of devices using this node */
  usedBy: string[]
  testing: boolean
  busy: boolean
  /** re-render tick for relative times */
  now: number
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

const state = computed(() => nodeCardState(props.node))
const tone = computed(() => latencyTone(props.node.latencyMs))
const testedAt = computed(() => relativeTime(props.node.latencyAt, props.now))
const ruleCount = computed(() => (props.node.rules ?? []).length)
const ruleOff = computed(() => (props.node.rules ?? []).filter(r => !r.enabled).length)
</script>

<template>
  <ResourceCard
    v-model:selected="selected"
    :title="node.name"
    :status="state.status"
    :pill="state.pill"
    :subtitle="`${node.protocol || '?'} · ${hostPort(node.server, node.port)}`"
    :meta-right="testedAt ? `测于 ${testedAt}` : ''"
    :meta-title="node.latencyAt ? formatTime(node.latencyAt) : undefined"
    :muted="!node.enabled"
  >
    <template #tags>
      <span class="sy-chip mono" :class="`sy-chip-${protocolTone(node.protocol)}`">{{ node.protocol || '?' }}</span>
      <span v-if="node.transport" class="sy-chip mono">{{ node.transport }}</span>
      <span v-if="node.security" class="sy-chip mono" :class="node.security === 'reality' ? 'sy-chip-signal' : ''">{{ node.security === 'reality' ? 'Reality' : node.security }}</span>
      <span class="sy-chip">{{ node.source || '手动添加' }}</span>
      <a-tooltip :title="ruleCount ? `默认出口是这个节点的设备会继承这些规则${ruleOff ? `（${ruleOff} 条已停用）` : ''}` : '还没有节点规则，点下方「规则」添加'">
        <button type="button" class="sy-chip sy-rules-chip" :class="ruleCount ? 'sy-chip-signal' : 'sy-chip-plain'" @click="emit('rules')">
          {{ ruleCount ? `${ruleCount} 条节点规则` : '无节点规则' }}
        </button>
      </a-tooltip>
    </template>
    <template #panel>
      <div>
        <div class="text-[12.5px] color-ant-text-secondary mb-1.5">
          被使用（{{ usedBy.length }}）
        </div>
        <OverflowChips :items="usedBy" :max="4" empty="暂未被使用" />
      </div>
      <div class="flex items-center gap-2 min-w-0">
        <a-spin v-if="testing" size="small" />
        <span v-else class="sy-chip mono" :class="tone === 'none' ? 'sy-chip-plain' : `sy-chip-${tone}`">
          延迟 {{ node.latencyMs === null ? '未测' : latencyText(node.latencyMs) }}
        </span>
        <span class="flex-1" />
        <a-button type="link" size="small" class="px-0!" :disabled="testing || !node.enabled" @click="emit('test')">
          <template #icon>
            <ThunderboltOutlined />
          </template>
          测速
        </a-button>
      </div>
    </template>
    <template #footer>
      <a-button type="link" size="small" class="px-0!" @click="emit('edit')">
        编辑
      </a-button>
      <a-button type="link" size="small" class="px-0!" @click="emit('rules')">
        规则
      </a-button>
      <a-button type="link" size="small" class="px-0!" :disabled="!node.shareLink" @click="emit('copy')">
        复制链接
      </a-button>
      <a-button type="link" size="small" class="px-0!" :loading="busy" @click="emit('toggle', !node.enabled)">
        {{ node.enabled ? '停用' : '启用' }}
      </a-button>
      <a-popconfirm
        :title="`删除节点「${node.name}」？`"
        :description="usedBy.length ? `正被「${usedBy.join('、')}」使用，需先改掉它们的出口或规则，否则删除会失败。` : undefined"
        ok-text="删除"
        :ok-button-props="{ danger: true }"
        @confirm="emit('remove')"
      >
        <a-button type="link" danger size="small" class="px-0!">
          删除
        </a-button>
      </a-popconfirm>
    </template>
  </ResourceCard>
</template>

<style scoped>
.sy-rules-chip {
  cursor: pointer;
  border: none;
  font-family: inherit;
}
.sy-rules-chip.sy-chip-plain { border: 1px solid var(--sy-line); }
.sy-rules-chip:hover { color: var(--sy-accent); }
</style>
