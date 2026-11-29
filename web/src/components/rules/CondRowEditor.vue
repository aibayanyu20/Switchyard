<script setup lang="ts">
import type { CondRow, CondType } from '@/utils/ruleTree'
import { DeleteOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { COND_META, newRow, SNIFF_NOTE, typesInBox } from '@/utils/ruleTree'
import CondValueInput from './CondValueInput.vue'

/** One condition: [type][value input][delete], with the example underneath. */
const props = withDefaults(defineProps<{ headless?: boolean }>(), { headless: false })
const row = defineModel<CondRow>('row', { required: true })
const emit = defineEmits<{ remove: [] }>()

const meta = computed(() => COND_META[row.value.type])
const typeOptions = computed(() => typesInBox(meta.value.box, props.headless).map(t => ({ value: t, label: COND_META[t].label })))
const sniff = computed(() => row.value.type === 'protocol' || row.value.type === 'client')

function changeType(t: CondType) {
  const from = COND_META[row.value.type]
  const to = COND_META[t]
  // keep typed values when both are free-text lists (e.g. 完整域名 ↔ 网站及其子域名)
  const keep = from.input === 'tags' && to.input === 'tags' && from.value === to.value
  row.value = { ...newRow(t, keep ? row.value.values : []), id: row.value.id }
}
</script>

<template>
  <div class="sy-crow">
    <a-select
      :value="row.type"
      :options="typeOptions"
      class="sy-crow-type"
      :popup-match-select-width="false"
      aria-label="条件类型"
      @update:value="(v: unknown) => changeType(v as CondType)"
    />
    <div class="sy-crow-input">
      <CondValueInput v-model:values="row.values" :type="row.type" :headless="headless" />
      <div class="text-caption sy-crow-ex">
        <template v-if="sniff">
          <span class="color-ant-warning">{{ SNIFF_NOTE }}</span>
          <InfoTip text="sing-box 要先看一眼连接的开头，才知道是什么流量；对网页基本没有影响，个别「服务器先说话」的协议会慢一点。" />
        </template>
        <template v-else-if="row.type === 'ruleSet'">
          <router-link :to="{ name: 'rules', query: { tab: 'sets' } }" target="_blank">
            管理规则集
          </router-link>
          <span>（在新标签页打开，改完回来重新选择）</span>
        </template>
        <template v-else>
          {{ meta.example }}
        </template>
      </div>
    </div>
    <a-tooltip title="删除这个条件">
      <a-button type="text" size="small" class="sy-crow-del" aria-label="删除这个条件" @click="emit('remove')">
        <template #icon>
          <DeleteOutlined />
        </template>
      </a-button>
    </a-tooltip>
  </div>
</template>

<style scoped>
.sy-crow {
  display: grid;
  grid-template-columns: 168px minmax(0, 1fr) auto;
  align-items: start;
  gap: 8px;
}
.sy-crow-type { width: 100%; }
.sy-crow-input { display: grid; gap: 2px; min-width: 0; }
.sy-crow-ex { color: var(--sy-faint); overflow-wrap: anywhere; }
.sy-crow-del { margin-top: 4px; color: var(--sy-faint); }

@media (max-width: 640px) {
  .sy-crow { grid-template-columns: minmax(0, 1fr) auto; }
  .sy-crow-type { grid-column: 1; }
  .sy-crow-del { grid-column: 2; grid-row: 1; margin-top: 0; }
  .sy-crow-input { grid-column: 1 / -1; }
}
</style>
