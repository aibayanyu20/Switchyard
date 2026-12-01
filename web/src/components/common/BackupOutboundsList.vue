<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import { ArrowDownOutlined, ArrowUpOutlined, CloseOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { backupExclude, BACKUPS_HINT, isExitRef, MAX_BACKUPS, memberName, moveBackup, sameBackups, sanitizeBackups } from '@/utils/failover'
import OutboundSelect from './OutboundSelect.vue'

/**
 * v0.16 备用节点 for one exit: 备用1 → 备用N, tried in order when the main exit is down
 * (switches back once it recovers). Only nodes / relays; hidden entirely when the main exit
 * is 直连 / 拦截. An empty list keeps today's behaviour: only the main exit is used.
 */
const props = withDefaults(defineProps<{
  /** the main exit these are backups of */
  primary: OutboundRef | undefined
  size?: 'small' | 'middle' | 'large'
  disabled?: boolean
  /** v0.16 status: the member in use right now (0 = main, 1 = 备用1 …; -1 / absent = unknown) */
  activeIndex?: number
}>(), { size: 'middle', disabled: false, activeIndex: -1 })
const model = defineModel<OutboundRef[]>('value', { default: () => [] })

const list = computed(() => model.value ?? [])
const shown = computed(() => isExitRef(props.primary))
const full = computed(() => list.value.length >= MAX_BACKUPS)
/** a new row waiting for its pick (not part of the model until something is chosen) */
const adding = ref(false)

// the parent stays authoritative, but a changed main exit must never leave itself /
// duplicates in the list (直连 / 拦截 clear it)
watch(() => props.primary, (p) => {
  const next = sanitizeBackups(p, list.value)
  if (!sameBackups(next, list.value))
    model.value = next
  if (!isExitRef(p))
    adding.value = false
})

function setAt(i: number, v: OutboundRef | undefined) {
  const next = [...list.value]
  if (v)
    next[i] = v
  else next.splice(i, 1)
  model.value = sanitizeBackups(props.primary, next)
}
function add(v: OutboundRef | undefined) {
  adding.value = false
  if (v)
    model.value = sanitizeBackups(props.primary, [...list.value, v])
}
function remove(i: number) {
  model.value = list.value.filter((_, k) => k !== i)
}
function move(i: number, delta: number) {
  model.value = moveBackup(list.value, i, delta)
}
</script>

<template>
  <div v-if="shown" class="sy-bol" role="group" aria-label="备用节点">
    <div v-for="(b, i) in list" :key="`${i}:${b}`" class="sy-bol-row">
      <span class="sy-bol-name text-body-sm">
        {{ memberName(i + 1) }}
        <span v-if="activeIndex === i + 1" class="sy-bol-now" title="主节点不可用，现在走这个">使用中</span>
      </span>
      <OutboundSelect
        :value="b"
        :exclude="backupExclude(primary, list, i)"
        nodes-only
        compact
        :warn-dead="false"
        :size="size"
        :disabled="disabled"
        placeholder="选择备用节点"
        class="sy-bol-select"
        @update:value="(v: OutboundRef | undefined) => setAt(i, v)"
      />
      <span class="sy-bol-ops">
        <a-button type="text" :size="size === 'large' ? 'middle' : 'small'" aria-label="上移" title="上移" :disabled="disabled || i === 0" @click="move(i, -1)">
          <template #icon>
            <ArrowUpOutlined />
          </template>
        </a-button>
        <a-button type="text" :size="size === 'large' ? 'middle' : 'small'" aria-label="下移" title="下移" :disabled="disabled || i === list.length - 1" @click="move(i, 1)">
          <template #icon>
            <ArrowDownOutlined />
          </template>
        </a-button>
        <a-button type="text" :size="size === 'large' ? 'middle' : 'small'" aria-label="删除" title="删除" :disabled="disabled" @click="remove(i)">
          <template #icon>
            <CloseOutlined />
          </template>
        </a-button>
      </span>
    </div>

    <div v-if="adding && !full" class="sy-bol-row">
      <span class="sy-bol-name text-body-sm">{{ memberName(list.length + 1) }}</span>
      <OutboundSelect
        :value="undefined"
        :exclude="backupExclude(primary, list, -1)"
        nodes-only
        compact
        :warn-dead="false"
        :size="size"
        :disabled="disabled"
        placeholder="选择备用节点"
        default-open
        class="sy-bol-select"
        @update:value="add"
      />
      <span class="sy-bol-ops">
        <a-button type="text" :size="size === 'large' ? 'middle' : 'small'" aria-label="取消" title="取消" @click="adding = false">
          <template #icon>
            <CloseOutlined />
          </template>
        </a-button>
      </span>
    </div>

    <div class="sy-bol-foot">
      <a-tooltip :title="full ? `最多 ${MAX_BACKUPS} 个` : undefined">
        <a-button type="link" size="small" class="sy-bol-add" :disabled="disabled || full || adding" @click="adding = true">
          <template #icon>
            <PlusOutlined />
          </template>
          添加备用节点
        </a-button>
      </a-tooltip>
      <span class="text-caption sy-bol-hint">{{ BACKUPS_HINT }}</span>
    </div>
  </div>
</template>

<style scoped>
.sy-bol {
  display: grid;
  gap: 6px;
  min-width: 0;
}
.sy-bol-row {
  display: grid;
  grid-template-columns: 64px minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-bol-name {
  display: inline-flex;
  flex-direction: column;
  color: var(--sy-muted);
  white-space: nowrap;
}
.sy-bol-now {
  color: var(--sy-warn);
  font-size: 12px;
  line-height: 16px;
}
.sy-bol-select {
  min-width: 0;
  width: 100%;
}
.sy-bol-ops {
  display: inline-flex;
  gap: 2px;
}
.sy-bol-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
}
.sy-bol-add {
  height: auto;
  padding: 0;
}
.sy-bol-hint {
  color: var(--sy-faint);
}
</style>
