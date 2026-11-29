<script setup lang="ts">
import type { CondBox, CondRow, CondType } from '@/utils/ruleTree'
import { PlusOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { BOX_META, BOXES, COND_META, COND_TYPES, newRow, orGroupOf, typesInBox } from '@/utils/ruleTree'
import CondRowEditor from './CondRowEditor.vue'

/**
 * The condition rows of one (flat) group, laid out in the four boxes 访问的目标 / 目标端口 /
 * 来源 / 其它. Rows inside a box are alternatives (see BOX_META hints); boxes are AND-ed.
 */
const props = withDefaults(defineProps<{ headless?: boolean }>(), { headless: false })
const rows = defineModel<CondRow[]>('rows', { required: true })

const boxes = computed(() => BOXES.filter(b => typesInBox(b, props.headless).length))
/** rows of a box, same-OR-group conditions next to each other */
const rowsIn = (b: CondBox) => rows.value
  .filter(r => COND_META[r.type].box === b)
  .sort((x, y) => COND_TYPES.indexOf(x.type) - COND_TYPES.indexOf(y.type))
/** boxes with rows (always 访问的目标 so there is a place to start) */
const shown = computed(() => boxes.value.filter(b => b === 'target' || rowsIn(b).length))
const hidden = computed(() => boxes.value.filter(b => !shown.value.includes(b)))

function menuFor(b: CondBox) {
  const used = new Set(rowsIn(b).map(r => r.type))
  return {
    items: typesInBox(b, props.headless).map(t => ({
      key: t,
      label: COND_META[t].label,
      // bool / single-value conditions only once per group
      disabled: used.has(t) && COND_META[t].input !== 'tags' && COND_META[t].input !== 'geo',
    })),
  }
}
function add(t: string | number) {
  rows.value = [...rows.value, newRow(t as CondType)]
}
function remove(id: string) {
  rows.value = rows.value.filter(r => r.id !== id)
}
function update(r: CondRow) {
  rows.value = rows.value.map(x => (x.id === r.id ? r : x))
}
</script>

<template>
  <div class="sy-cbx">
    <template v-for="(b, i) in shown" :key="b">
      <div v-if="i > 0" class="sy-cbx-and" aria-hidden="true">
        <span>并且</span>
      </div>
      <section class="sy-cbx-box" :aria-label="BOX_META[b].title">
        <header class="sy-cbx-head">
          <span class="text-body-sm font-500">{{ BOX_META[b].title }}</span>
          <span class="text-caption sy-cbx-hint">{{ BOX_META[b].hint }}</span>
        </header>
        <div v-if="rowsIn(b).length" class="sy-cbx-rows">
          <template v-for="(r, j) in rowsIn(b)" :key="r.id">
            <div v-if="j > 0" class="text-caption sy-cbx-or">{{ orGroupOf(rowsIn(b)[j - 1]!.type) === orGroupOf(r.type) ? '或' : '并且' }}</div>
            <CondRowEditor :row="r" :headless="headless" @update:row="update" @remove="remove(r.id)" />
          </template>
        </div>
        <a-dropdown :menu="menuFor(b)" :trigger="['click']" @menu-click="(e: { key: string | number }) => add(e.key)">
          <a-button size="small" type="dashed" class="sy-cbx-add">
            <template #icon>
              <PlusOutlined />
            </template>
            添加条件
          </a-button>
        </a-dropdown>
      </section>
    </template>
    <div v-if="hidden.length" class="sy-cbx-more">
      <span class="text-caption color-ant-text-tertiary">还可以限定：</span>
      <a-dropdown v-for="b in hidden" :key="b" :menu="menuFor(b)" :trigger="['click']" @menu-click="(e: { key: string | number }) => add(e.key)">
        <a-button size="small" type="text">
          <template #icon>
            <PlusOutlined />
          </template>
          {{ BOX_META[b].title }}
        </a-button>
      </a-dropdown>
    </div>
  </div>
</template>

<style scoped>
.sy-cbx { display: grid; gap: 8px; min-width: 0; }
.sy-cbx-box {
  display: grid;
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  min-width: 0;
}
.sy-cbx-head { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; }
.sy-cbx-hint { color: var(--sy-faint); }
.sy-cbx-rows { display: grid; gap: 8px; min-width: 0; }
.sy-cbx-or { color: var(--sy-faint); padding-inline-start: 4px; }
.sy-cbx-add { justify-self: start; }
.sy-cbx-and {
  display: flex;
  align-items: center;
  gap: 8px;
  color: var(--sy-muted);
  font-size: 12px;
}
.sy-cbx-and::before, .sy-cbx-and::after {
  content: '';
  flex: 1;
  border-top: 1px dashed var(--sy-line-strong);
}
.sy-cbx-and span {
  padding: 0 8px;
  border-radius: 999px;
  background: var(--sy-sunken);
  line-height: 20px;
}
.sy-cbx-more { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; }
</style>
