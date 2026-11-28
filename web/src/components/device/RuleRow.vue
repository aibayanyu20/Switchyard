<script setup lang="ts">
import type { Rule } from '@/api/types'
import { ArrowRightOutlined, DeleteOutlined, EditOutlined, HolderOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useNodesStore } from '@/stores/nodes'
import { describeRule, geoipName, geositeName, ruleChips } from '@/utils/rules'

const props = defineProps<{
  rule: Rule
  index: number
  mark: 'matched' | 'uncertain' | null
}>()
const emit = defineEmits<{ edit: [], remove: [], toggle: [enabled: boolean] }>()

const nodesStore = useNodesStore()
const chips = computed(() => ruleChips(props.rule.match).map(c => ({
  ...c,
  friendly: c.key === 'geosite' ? geositeName(c.value) : c.key === 'geoip' ? geoipName(c.value) : '',
})))
const MAX_CHIPS = 8
const expanded = ref(false)
const shownChips = computed(() => expanded.value ? chips.value : chips.value.slice(0, MAX_CHIPS))
const hidden = computed(() => chips.value.length - shownChips.value.length)
const description = computed(() => describeRule(props.rule, nodesStore.label))
</script>

<template>
  <div class="sy-rule" :class="{ 'is-off': !rule.enabled, 'is-matched': mark === 'matched', 'is-uncertain': mark === 'uncertain' }">
    <span class="sy-grip" aria-label="拖动排序" title="拖动排序"><HolderOutlined /></span>
    <span class="mono sy-idx">#{{ index + 1 }}</span>
    <div class="sy-body" @dblclick="emit('edit')">
      <div class="sy-chips">
        <span v-if="rule.note" class="sy-note">{{ rule.note }}</span>
        <span v-for="(c, i) in shownChips" :key="i" class="sy-chip" :class="`k-${c.key}`" :title="c.friendly || undefined"><i>{{ c.label }}</i>{{ c.value }}</span>
        <a v-if="hidden > 0" class="sy-more" @click.prevent="expanded = true">还有 {{ hidden }} 项</a>
        <a v-else-if="expanded && chips.length > MAX_CHIPS" class="sy-more" @click.prevent="expanded = false">收起</a>
      </div>
      <div class="sy-desc">
        {{ description }}
      </div>
    </div>
    <ArrowRightOutlined class="sy-arrow" />
    <OutboundTag :value="rule.outbound" class="sy-target" />
    <div class="sy-ops">
      <a-tooltip :title="rule.enabled ? '已启用' : '已停用'">
        <a-switch size="small" :checked="rule.enabled" aria-label="启用规则" @change="(v: unknown) => emit('toggle', !!v)" />
      </a-tooltip>
      <a-tooltip title="高级编辑">
        <a-button type="text" size="small" aria-label="高级编辑" @click="emit('edit')">
          <template #icon>
            <EditOutlined />
          </template>
        </a-button>
      </a-tooltip>
      <a-button type="text" size="small" danger aria-label="删除规则" @click="emit('remove')">
        <template #icon>
          <DeleteOutlined />
        </template>
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-rule {
  display: grid;
  grid-template-columns: 18px 34px minmax(0, 1fr) 16px auto auto;
  align-items: center;
  gap: 8px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  background: var(--sy-surface);
  transition: border-color .15s, background-color .15s;
}
.sy-rule.is-off { opacity: .55; }
.sy-rule.is-matched { border-color: var(--sy-accent); background: var(--sy-accent-soft); }
.sy-rule.is-uncertain { border-color: var(--sy-signal); background: var(--sy-signal-soft); }
.sy-grip { cursor: grab; color: var(--sy-faint); display: flex; }
.sy-idx { color: var(--sy-faint); font-size: 12px; }
.sy-body { display: grid; gap: 4px; min-width: 0; }
.sy-chips { display: flex; flex-wrap: wrap; gap: 4px 6px; min-width: 0; }
.sy-more { font-size: 12px; align-self: center; }
.sy-desc { font-size: 12.5px; color: var(--sy-muted); line-height: 18px; }
.sy-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  padding: 1px 7px;
  border-radius: 5px;
  background: var(--sy-sunken);
  font-family: var(--sy-font-mono);
  font-size: 12px;
  line-height: 20px;
  color: var(--sy-fg);
  word-break: break-all;
}
.sy-chip i { font-style: normal; font-family: var(--sy-font-body); font-size: 11px; color: var(--sy-muted); }
.sy-chip.k-geosite i, .sy-chip.k-geoip i { color: var(--sy-signal); }
.sy-note { font-size: 12.5px; font-weight: 500; color: var(--sy-fg); align-self: center; }
.sy-arrow { color: var(--sy-faint); font-size: 12px; }
.sy-target { max-width: 180px; }
.sy-ops { display: flex; align-items: center; gap: 2px; }

@media (max-width: 640px) {
  .sy-rule { grid-template-columns: 18px 30px minmax(0, 1fr); }
  .sy-arrow { display: none; }
  .sy-target { grid-column: 3; justify-self: start; }
  .sy-ops { grid-column: 1 / -1; justify-content: flex-end; }
}
</style>
