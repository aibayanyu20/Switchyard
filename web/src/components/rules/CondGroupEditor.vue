<script setup lang="ts">
import type { CondGroup } from '@/utils/ruleTree'
import { ApartmentOutlined, DeleteOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { disableCombination, enableCombination, groupPathLabel, MAX_CHILDREN, newGroup } from '@/utils/ruleTree'
import CondBoxes from './CondBoxes.vue'

/**
 * A condition group: flat (the four boxes) or a combination of child groups (组合条件),
 * recursively. `depth` 1 = the rule itself; child groups may combine further while depth < 3.
 */
const props = withDefaults(defineProps<{
  depth?: number
  headless?: boolean
  /** position of this group among its ancestors ([] = the rule itself) — nested labels read 第 1 组 › 第 2 组 */
  path?: number[]
  /** groups to mark as invalid (empty) after a failed save */
  errorIds?: readonly string[]
  /** child-group cap of THIS group (nested groups always use MAX_CHILDREN) */
  maxChildren?: number
}>(), { depth: 1, headless: false, path: () => [], errorIds: () => [], maxChildren: MAX_CHILDREN })
const group = defineModel<CondGroup>('group', { required: true })

const MAX_UI_DEPTH = 3
const combined = computed(() => group.value.groups.length > 0)
const modeOptions = [
  { value: 'and', label: '同时满足全部（并且）' },
  { value: 'or', label: '满足任意一组（或者）' },
]
const joiner = computed(() => (group.value.mode === 'or' ? '或者' : '并且'))

function addGroup() {
  if (group.value.groups.length < props.maxChildren)
    group.value.groups.push(newGroup())
}
function removeGroup(i: number) {
  group.value.groups.splice(i, 1)
}
function combineChild(i: number) {
  enableCombination(group.value.groups[i]!)
}
function uncombineChild(i: number) {
  disableCombination(group.value.groups[i]!)
}
const labelOf = (i: number) => groupPathLabel([...props.path, i])
const canUncombine = (g: CondGroup) => g.groups.length <= 1 && !(g.groups[0]?.groups.length)
</script>

<template>
  <div class="sy-cge">
    <CondBoxes v-if="!combined" v-model:rows="group.rows" :headless="headless" />
    <template v-else>
      <div class="sy-cge-mode">
        <span class="text-body-sm">这些组之间：</span>
        <a-select v-model:value="group.mode" :options="modeOptions" class="sy-cge-mode-select" aria-label="组合方式" />
      </div>
      <template v-for="(child, i) in group.groups" :key="child.id">
        <div v-if="i > 0" class="sy-cge-join" aria-hidden="true">
          <span>{{ joiner }}</span>
        </div>
        <section
          class="sy-cge-card"
          :class="{ 'is-inverted': child.invert, 'is-error': errorIds.includes(child.id) }"
          :data-cond-group="child.id"
          :aria-label="labelOf(i)"
          :aria-invalid="errorIds.includes(child.id) || undefined"
        >
          <header class="sy-cge-head">
            <span class="text-body-sm font-500">{{ labelOf(i) }}</span>
            <span v-if="errorIds.includes(child.id)" class="text-caption color-ant-error">还没有任何条件</span>
            <label class="sy-cge-inv text-caption">
              <a-switch v-model:checked="child.invert" size="small" />
              反过来（不满足时成立）
            </label>
            <span class="flex-1" />
            <a-tooltip v-if="!child.groups.length" :title="depth + 1 >= MAX_UI_DEPTH ? '最多嵌套 3 层' : '把这一组再拆成几组'">
              <a-button size="small" type="text" :disabled="depth + 1 >= MAX_UI_DEPTH" aria-label="在这一组里再组合" @click="combineChild(i)">
                <template #icon>
                  <ApartmentOutlined />
                </template>
              </a-button>
            </a-tooltip>
            <a-tooltip v-else-if="canUncombine(child)" title="取消这一组里的组合">
              <a-button size="small" type="text" @click="uncombineChild(i)">
                取消组合
              </a-button>
            </a-tooltip>
            <a-tooltip title="删除这一组">
              <a-button size="small" type="text" class="sy-cge-del" aria-label="删除这一组" @click="removeGroup(i)">
                <template #icon>
                  <DeleteOutlined />
                </template>
              </a-button>
            </a-tooltip>
          </header>
          <CondGroupEditor v-model:group="group.groups[i]!" :depth="depth + 1" :headless="headless" :path="[...path, i]" :error-ids="errorIds" />
        </section>
      </template>
      <a-tooltip :title="group.groups.length >= maxChildren ? `最多 ${maxChildren} 组` : undefined">
        <a-button type="dashed" class="sy-cge-addgroup" :disabled="group.groups.length >= maxChildren" @click="addGroup">
          <template #icon>
            <PlusOutlined />
          </template>
          添加一组条件
        </a-button>
      </a-tooltip>
    </template>
  </div>
</template>

<style scoped>
.sy-cge { display: grid; gap: 8px; min-width: 0; }
.sy-cge-mode { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
.sy-cge-mode-select { width: 220px; max-width: 100%; }
.sy-cge-card {
  display: grid;
  gap: 8px;
  padding: 10px;
  border: 1px solid var(--sy-line-strong);
  border-inline-start: 3px solid var(--sy-accent);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  min-width: 0;
}
.sy-cge-card.is-inverted { border-inline-start-color: var(--sy-signal); }
.sy-cge-card.is-error { border-color: var(--sy-bad); border-inline-start-color: var(--sy-bad); }
.sy-cge-head { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 10px; }
.sy-cge-inv { display: inline-flex; align-items: center; gap: 6px; color: var(--sy-muted); cursor: pointer; }
.sy-cge-del { color: var(--sy-faint); }
.sy-cge-join { display: flex; justify-content: center; }
.sy-cge-join span {
  padding: 0 10px;
  border-radius: 999px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 12px;
  line-height: 20px;
}
.sy-cge-addgroup { justify-self: start; }
</style>
