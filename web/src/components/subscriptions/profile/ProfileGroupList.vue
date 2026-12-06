<script setup lang="ts">
import type { ProfileGroup, SelectPick } from '@/api/types'
import { DownOutlined, HolderOutlined, PlusOutlined, UpOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { pickFirst } from '@/utils/deviceProfile'
import { GROUP_TEMPLATES, groupReachesProxy, groupUsers, kindInfo, memberSummary } from '@/utils/profileGroups'
import DevicePickSelect from './DevicePickSelect.vue'
import ProfileGroupEditor from './ProfileGroupEditor.vue'

/**
 * v0.18 「分组」 card body of the 规则方案 page: what the clients show, in order —
 * 节点选择 / 自动选择 (fixed), the custom groups (drag to reorder; a row expands into its
 * editor, one at a time), then the auto groups (read-only).
 */
const props = withDefaults(defineProps<{
  /** the profile's rules (draft targets) + 最后兜底, for 「被 N 处使用」 */
  rules: readonly { target: string, note?: string }[]
  finalTarget: string
  /** groups added in this visit (templates offered) */
  newIds: readonly number[]
  /** id → problems (invalid drafts) */
  invalid: Readonly<Record<number, boolean>>
  /** id → server problems of the last failed save */
  serverProblems: Readonly<Record<number, readonly string[]>>
  /** a save / 完成 was tried: show every problem */
  submitted: readonly number[]
  /** auto groups (servers / external subscriptions), read-only */
  autoGroups: readonly { key: string, name: string, hint: string }[]
  flashId?: number | null
  /**
   * v0.32 a device-private copy: 「这台设备用哪个」 under each 手动选择 group (group id → the saved
   * picks). undefined = a shared profile (no picker).
   */
  picks?: Readonly<Record<number, SelectPick>>
  /** v0.32 a device-private copy: the pickers and the device wording (picks may still be loading) */
  forDevice?: boolean
  /** v0.32 the picks could not be loaded (the pickers offer 重试) */
  picksFailed?: boolean
}>(), { flashId: null, picks: undefined, forDevice: false, picksFailed: false })
const groups = defineModel<ProfileGroup[]>('groups', { required: true })
const expanded = defineModel<number | null>('expanded', { required: true })
const emit = defineEmits<{ add: [template?: string], remove: [id: number], done: [id: number], retryPicks: [] }>()

const relays = useRelaysStore()
const subs = useSubscriptionsStore()
const nodes = useNodesStore()

const lookup = computed(() => ({
  server: (id: number) => relays.byId(id)?.name,
  ext: subs.extName,
  node: (id: number) => nodes.nodes.find(n => n.id === id),
  group: (id: number) => groups.value.find(g => g.id === id)?.name,
}))
const usedCount = (id: number) => groupUsers(id, { rules: props.rules, finalTarget: props.finalTarget, groups: groups.value }).length
// 节点选择 lists only the groups that do not contain it themselves (like the server's resolve())
const outsideSelect = computed(() => new Set(groups.value.filter(g => groupReachesProxy(groups.value, g.id)).map(g => g.id)))
const selectGroupsText = computed(() => {
  const n = groups.value.length - outsideSelect.value.size
  if (!n)
    return ''
  return n === groups.value.length ? '、下面的分组' : `、下面的 ${n} 个分组`
})

function toggle(id: number) {
  if (expanded.value === id)
    emit('done', id)
  else expanded.value = id
}
function update(i: number, g: ProfileGroup) {
  groups.value = groups.value.map((x, j) => (j === i ? g : x))
}
/** 「这台设备用哪个」: that member first */
function pick(i: number, member: string) {
  const g = groups.value[i]
  if (g)
    update(i, pickFirst(g, member))
}
</script>

<template>
  <div class="grid gap-2">
    <div class="sy-pgl-row is-fixed">
      <span />
      <span class="sy-pgl-main">
        <span class="font-500">节点选择</span>
        <span class="sy-chip">手动</span>
        <span v-if="forDevice" class="sy-pgl-sum text-caption text-sy-faint">内置 · 在这台设备上 = 它的默认出口</span>
        <span v-else class="sy-pgl-sum text-caption text-sy-faint">内置 · 包含自动选择{{ selectGroupsText }}和所有节点</span>
      </span>
      <span class="sy-chip sy-chip-plain">固定</span>
    </div>
    <div class="sy-pgl-row is-fixed">
      <span />
      <span class="sy-pgl-main">
        <span class="font-500">自动选择</span>
        <span class="sy-chip">自动测速</span>
        <span v-if="forDevice" class="sy-pgl-sum text-caption text-sy-faint">内置 · 在这台设备上 = 它的默认出口</span>
        <span v-else class="sy-pgl-sum text-caption text-sy-faint">内置 · 所有节点里自动用最快的</span>
      </span>
      <span class="sy-chip sy-chip-plain">固定</span>
    </div>

    <div v-if="!groups.length" class="sy-pgl-empty">
      <div class="text-body-sm">
        还没有自定义分组
      </div>
      <div class="text-caption text-sy-faint mt-1">
        比如建一个「AI」分组只放美国节点，再加一条规则让 ChatGPT 走它。可以从模板开始：
      </div>
      <div class="flex flex-wrap justify-center gap-1.5 mt-2">
        <a-tooltip v-for="t in GROUP_TEMPLATES" :key="t.key" :title="t.description">
          <a-button size="small" @click="emit('add', t.key)">
            {{ t.label }}
          </a-button>
        </a-tooltip>
      </div>
    </div>
    <VueDraggable v-else v-model="groups" handle=".sy-pgl-grip" :animation="150" :disabled="groups.length < 2" class="grid gap-2">
      <div v-for="(g, i) in groups" :id="`rpg-${g.id}`" :key="g.id" class="sy-pgl-item" :class="{ 'is-flash': flashId === g.id }">
        <div class="sy-pgl-row" :class="{ 'is-open': expanded === g.id, 'is-invalid': invalid[g.id] || serverProblems[g.id]?.length }">
          <HolderOutlined class="sy-pgl-grip" :class="{ 'opacity-0': groups.length < 2 }" aria-label="拖动排序" />
          <button type="button" class="sy-pgl-main sy-pgl-btn" :aria-expanded="expanded === g.id" @click="toggle(g.id)">
            <span class="font-500 sy-pgl-name">{{ g.name || '未命名分组' }}</span>
            <span class="sy-chip sy-chip-accent">{{ kindInfo(g.kind).short }}</span>
            <span v-if="invalid[g.id]" class="sy-chip sy-chip-bad">未填完</span>
            <span v-else-if="serverProblems[g.id]?.length" class="sy-chip sy-chip-bad">保存未通过</span>
            <span class="sy-pgl-sum text-caption text-sy-faint">
              {{ memberSummary(g, lookup) }}{{ usedCount(g.id) ? ` · 被 ${usedCount(g.id)} 处使用` : '' }}{{ outsideSelect.has(g.id) ? ' · 含节点选择，所以不放进节点选择' : '' }}
            </span>
          </button>
          <a-button type="text" size="small" :aria-label="expanded === g.id ? '收起' : '编辑'" @click="toggle(g.id)">
            <template #icon>
              <UpOutlined v-if="expanded === g.id" />
              <DownOutlined v-else />
            </template>
          </a-button>
          <DevicePickSelect
            v-if="forDevice && g.kind === 'select'"
            :group="g"
            :pick="picks?.[g.id]"
            :loaded="picks !== undefined"
            :lookup="lookup"
            :failed="picksFailed"
            @pick="m => pick(i, m)"
            @retry="emit('retryPicks')"
          />
        </div>
        <ProfileGroupEditor
          v-if="expanded === g.id"
          :group="g"
          :groups="groups"
          :is-new="newIds.includes(g.id)"
          :submitted="submitted.includes(g.id)"
          :server-problems="serverProblems[g.id]"
          @update:group="v => update(i, v)"
          @done="emit('done', g.id)"
          @remove="emit('remove', g.id)"
        />
      </div>
    </VueDraggable>

    <div class="flex flex-wrap items-center gap-2">
      <a-button size="small" @click="emit('add')">
        <template #icon>
          <PlusOutlined />
        </template>
        新建分组
      </a-button>
    </div>

    <template v-if="autoGroups.length">
      <div class="text-caption text-sy-faint mt-1">
        自动生成（不用设置）
      </div>
      <div v-for="a in autoGroups" :key="a.key" class="sy-pgl-row is-fixed">
        <span />
        <span class="sy-pgl-main">
          <span class="font-500">{{ a.name }}</span>
          <span class="sy-chip">手动</span>
          <span class="sy-pgl-sum text-caption text-sy-faint">{{ a.hint }}</span>
        </span>
        <span class="sy-chip sy-chip-plain">自动</span>
      </div>
    </template>
  </div>
</template>

<style scoped>
.sy-pgl-item { min-width: 0; border-radius: var(--sy-radius-md); }
.sy-pgl-item.is-flash .sy-pgl-row { border-color: var(--sy-warn); box-shadow: 0 0 0 2px var(--sy-warn-soft); }
.sy-pgl-row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 8px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-pgl-row.is-fixed { background: var(--sy-sunken); }
.sy-pgl-row.is-open {
  border-color: var(--sy-accent);
  border-bottom-left-radius: 0;
  border-bottom-right-radius: 0;
}
.sy-pgl-row.is-invalid:not(.is-open) { border-color: var(--sy-bad); }
.sy-pgl-grip { cursor: grab; color: var(--sy-faint); }
.sy-pgl-main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  min-width: 0;
}
.sy-pgl-btn {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  text-align: start;
  cursor: pointer;
}
.sy-pgl-btn:hover .sy-pgl-name { color: var(--sy-accent); }
.sy-pgl-btn:focus-visible { outline: 2px solid var(--sy-accent); outline-offset: 2px; border-radius: var(--sy-radius-sm); }
.sy-pgl-name { overflow-wrap: anywhere; }
.sy-pgl-sum { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
.sy-pgl-empty {
  padding: 16px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  text-align: center;
}
</style>
