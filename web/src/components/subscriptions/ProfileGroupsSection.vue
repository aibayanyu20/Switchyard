<script setup lang="ts">
import type { ProfileGroup } from '@/api/types'
import type { GroupDraft } from '@/utils/profileGroups'
import { HolderOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { buildTemplate, GROUP_TEMPLATES, groupReachesProxy, groupUsers, kindInfo, MAX_GROUPS, memberSummary, nextGroupId } from '@/utils/profileGroups'
import { isExitServer } from '@/utils/servers'
import ProfileGroupModal from './ProfileGroupModal.vue'

/**
 * v0.17 「分组」 of a 规则方案: the list the clients will show (节点选择 / 自动选择
 * fixed on top, then the custom groups in drag order), add / edit / delete.
 * Deleting is handed to the parent (it may have to switch rules to 节点选择).
 */
const props = defineProps<{
  /** the profile's rules + 最后兜底 (draft), for 「被 N 处使用」 and new ids */
  rules: readonly { target: string, note?: string }[]
  finalTarget: string
}>()
const groups = defineModel<ProfileGroup[]>('groups', { required: true })
const emit = defineEmits<{ remove: [id: number] }>()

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
const newId = computed(() => nextGroupId(groups.value, [...props.rules.map(r => r.target), props.finalTarget]))
// v0.17: 节点选择 lists only the groups that do not contain it themselves
// (directly or through other groups), like the server's resolve()
const outsideSelect = computed(() => new Set(groups.value.filter(g => groupReachesProxy(groups.value, g.id)).map(g => g.id)))
const selectGroupsText = computed(() => {
  const n = groups.value.length - outsideSelect.value.size
  if (!n)
    return ''
  return n === groups.value.length ? '、下面的分组' : `、下面的 ${n} 个分组`
})

const editorOpen = ref(false)
const editing = ref<ProfileGroup | null>(null)
function add(template?: string) {
  if (groups.value.length >= MAX_GROUPS) {
    feedback.message.warning(`一个方案最多 ${MAX_GROUPS} 个分组`)
    return
  }
  editing.value = null
  // a template from the empty state opens the editor prefilled
  preset.value = template ? buildTemplate(template, relays.relays.filter(isExitServer).map(r => r.id), groups.value.map(g => g.name)) : null
  editorOpen.value = true
}
const preset = ref<GroupDraft | null>(null)
function edit(g: ProfileGroup) {
  editing.value = g
  preset.value = null
  editorOpen.value = true
}
function onSave(g: ProfileGroup) {
  const i = groups.value.findIndex(x => x.id === g.id)
  if (i >= 0)
    groups.value.splice(i, 1, g)
  else groups.value.push(g)
}
</script>

<template>
  <section class="grid gap-2">
    <div class="flex items-center gap-2 flex-wrap">
      <span class="text-body-sm font-500">分组（{{ groups.length + 2 }}）</span>
      <span class="text-caption text-sy-faint">订阅用户的客户端里能看到、能切换的分组，从上到下按这个顺序显示</span>
      <span class="flex-1" />
      <a-button size="small" @click="add()">
        <template #icon>
          <PlusOutlined />
        </template>
        新建分组
      </a-button>
    </div>

    <div class="sy-pgs-row is-fixed">
      <span />
      <span class="sy-pgs-main">
        <span class="font-500">节点选择</span>
        <span class="sy-chip">手动</span>
        <span class="sy-pgs-sum text-caption text-sy-faint">内置 · 包含自动选择{{ selectGroupsText }}和所有节点</span>
      </span>
      <span class="sy-chip sy-chip-plain">固定</span>
    </div>
    <div class="sy-pgs-row is-fixed">
      <span />
      <span class="sy-pgs-main">
        <span class="font-500">自动选择</span>
        <span class="sy-chip">自动测速</span>
        <span class="sy-pgs-sum text-caption text-sy-faint">内置 · 所有节点里自动用最快的</span>
      </span>
      <span class="sy-chip sy-chip-plain">固定</span>
    </div>

    <div v-if="!groups.length" class="sy-pgs-empty">
      <div class="text-body-sm">
        还没有自定义分组
      </div>
      <div class="text-caption text-sy-faint mt-1">
        比如建一个「AI」分组只放美国节点，再加一条规则让 ChatGPT 走它。也可以从模板开始：
      </div>
      <div class="flex flex-wrap justify-center gap-1.5 mt-2">
        <a-button v-for="t in GROUP_TEMPLATES" :key="t.key" size="small" @click="add(t.key)">
          {{ t.label }}
        </a-button>
      </div>
    </div>
    <VueDraggable v-else v-model="groups" handle=".sy-pgs-grip" :animation="150" :disabled="groups.length < 2" class="grid gap-1.5">
      <div v-for="g in groups" :key="g.id" class="sy-pgs-row">
        <HolderOutlined class="sy-pgs-grip" :class="{ 'opacity-0': groups.length < 2 }" aria-label="拖动排序" />
        <button type="button" class="sy-pgs-main sy-pgs-btn" @click="edit(g)">
          <span class="font-500 sy-pgs-name">{{ g.name }}</span>
          <span class="sy-chip sy-chip-accent">{{ kindInfo(g.kind).short }}</span>
          <span class="sy-pgs-sum text-caption text-sy-faint">
            {{ memberSummary(g, lookup) }}{{ usedCount(g.id) ? ` · 被 ${usedCount(g.id)} 处使用` : '' }}{{ outsideSelect.has(g.id) ? ' · 含节点选择，所以不放进节点选择' : '' }}
          </span>
        </button>
        <span class="flex gap-1">
          <a-button type="text" size="small" @click="edit(g)">
            编辑
          </a-button>
          <a-button type="text" size="small" danger @click="emit('remove', g.id)">
            删除
          </a-button>
        </span>
      </div>
    </VueDraggable>
    <div class="text-caption text-sy-faint">
      之后还有每台服务器、每个外部订阅自动生成的分组。规则和「最后兜底」都可以选「分组 · 名字」作为出口
    </div>

    <ProfileGroupModal v-model:open="editorOpen" :group="editing" :preset="preset" :groups="groups" :new-id="newId" @save="onSave" />
  </section>
</template>

<style scoped>
.sy-pgs-row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  padding: 6px 8px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-pgs-row.is-fixed { background: var(--sy-sunken); }
.sy-pgs-grip { cursor: grab; color: var(--sy-faint); }
.sy-pgs-main {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  min-width: 0;
}
.sy-pgs-btn {
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: inherit;
  text-align: start;
  cursor: pointer;
}
.sy-pgs-btn:hover .sy-pgs-name { color: var(--sy-accent); }
.sy-pgs-name { overflow-wrap: anywhere; }
.sy-pgs-sum { flex: 1 1 200px; min-width: 0; overflow-wrap: anywhere; }
.sy-pgs-empty {
  padding: 16px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  text-align: center;
}
</style>
