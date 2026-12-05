<script setup lang="ts">
import type { GroupKind, ProfileGroup } from '@/api/types'
import { CheckOutlined, CloseOutlined, DeleteOutlined, HolderOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { VueDraggable } from 'vue-draggable-plus'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import {
  buildTemplate,
  GROUP_KINDS,
  GROUP_TEMPLATES,
  keywordMatches,
  keywordPreviewText,
  kindInfo,
  memberLabel,
  memberPickerTree,
  normalizeKeywords,
  previewPool,
  validateGroup,
} from '@/utils/profileGroups'
import { isExitServer } from '@/utils/servers'

/**
 * v0.18 the inline editor of one 自定义分组, right under its row on the 规则方案 page (was the
 * 编辑分组 dialog on top of the 编辑规则方案 dialog). Every change goes straight into the
 * profile draft (v-model:group); problems mark the row and block 保存, like rules.
 */
const props = withDefaults(defineProps<{
  /** every group of the profile (draft), for name checks and 其他分组 */
  groups: readonly ProfileGroup[]
  /** added in this visit: offer 常用模板 */
  isNew?: boolean
  /** show every problem (完成 / 保存 was tried) */
  submitted?: boolean
  /** what the server said about this group on the last failed save */
  serverProblems?: readonly string[]
}>(), { isNew: false, submitted: false, serverProblems: () => [] })
const group = defineModel<ProfileGroup>('group', { required: true })
const emit = defineEmits<{ done: [], remove: [] }>()

const relays = useRelaysStore()
const subs = useSubscriptionsStore()
const nodes = useNodesStore()
onMounted(() => {
  void relays.ensure()
  void subs.ensureExternals()
  void nodes.ensure()
})

let seq = 0
const g0 = group.value
const name = ref(g0.name)
const kind = ref<GroupKind>(g0.kind)
const members = ref((g0.members ?? []).map(ref => ({ key: ++seq, ref })))
const include = ref<string[]>([...(g0.include ?? [])])
const exclude = ref<string[]>([...(g0.exclude ?? [])])
const picked = ref<string | undefined>(undefined)

const selfId = computed(() => group.value.id)
const servers = computed(() => relays.relays.filter(isExitServer).map(r => ({ id: r.id, name: r.name })))
const others = computed(() => props.groups.filter(g => g.id !== selfId.value))
const lookup = computed(() => ({
  server: (id: number) => relays.byId(id)?.name,
  ext: subs.extName,
  node: (id: number) => nodes.nodes.find(n => n.id === id),
  group: (id: number) => props.groups.find(g => g.id === id)?.name,
}))

function applyTemplate(key: string) {
  const d = buildTemplate(key, servers.value.map(s => s.id), others.value.map(g => g.name))
  if (!d)
    return
  name.value = d.name
  kind.value = d.kind
  members.value = d.members.map(ref => ({ key: ++seq, ref }))
  include.value = [...d.include]
  exclude.value = [...d.exclude]
}

// ---- 成员 picker ----
const tree = computed(() => memberPickerTree({
  servers: servers.value,
  exts: subs.externals.map(e => ({ id: e.id, name: e.enabled ? e.name : `${e.name}（已停用）` })),
  nodes: nodes.nodes,
  groups: [...others.value, { id: selfId.value, name: name.value, members: members.value.map(m => m.ref) }],
  selfId: selfId.value,
  selected: members.value.map(m => m.ref),
}))
function addMember(v: unknown) {
  const ref = typeof v === 'string' ? v : ''
  if (ref && !ref.startsWith('#') && !members.value.some(m => m.ref === ref))
    members.value.push({ key: ++seq, ref })
  setTimeout(() => (picked.value = undefined))
}
function removeMember(i: number) {
  members.value.splice(i, 1)
}

// ---- 按名字自动加入 ----
// only nodes of enabled, deployed exit servers reach a subscription
const liveServer = (id: number) => {
  const r = relays.byId(id)
  return !!r && r.enabled && !!r.deployedAt && isExitServer(r)
}
const pool = computed(() => previewPool(nodes.nodes, id => subs.externals.find(e => e.id === id)?.enabled ?? false, liveServer, kind.value === 'select'))
const matched = computed(() => keywordMatches(pool.value, include.value, exclude.value))
const previewText = computed(() => keywordPreviewText(matched.value.map(n => n.name)))

// ---- live apply ----
const draft = computed<ProfileGroup>(() => ({
  id: selfId.value,
  name: name.value.trim(),
  kind: kind.value,
  members: members.value.map(m => m.ref),
  include: normalizeKeywords(include.value),
  exclude: normalizeKeywords(exclude.value),
}))
watch(draft, (d) => {
  if (JSON.stringify(d) !== JSON.stringify(group.value))
    group.value = d
}, { deep: true })

const problems = computed(() => validateGroup({ ...draft.value, name: name.value }, props.groups))
const shown = computed(() => (props.submitted ? problems.value : { name: name.value.trim() ? problems.value.name : undefined }))

const root = useTemplateRef<HTMLElement>('root')
onMounted(() => {
  if (props.isNew && !name.value)
    root.value?.querySelector<HTMLInputElement>('input')?.focus()
})
function onKeydown(e: KeyboardEvent) {
  if (e.key === 'Escape' && !e.defaultPrevented) {
    const t = e.target as HTMLElement | null
    if (t?.closest('.ant-select-open, .ant-select-dropdown'))
      return
    e.stopPropagation()
    emit('done')
  }
}
</script>

<template>
  <div ref="root" class="sy-pge" role="region" aria-label="编辑分组" @keydown="onKeydown">
    <section v-if="isNew" class="grid gap-1.5">
      <div class="text-body-sm font-500">
        常用模板 <span class="text-caption text-sy-faint font-400">点一下自动填好，再按需要改</span>
      </div>
      <div class="flex flex-wrap gap-1.5">
        <a-tooltip v-for="t in GROUP_TEMPLATES" :key="t.key" :title="t.description">
          <a-button size="small" @click="applyTemplate(t.key)">
            {{ t.label }}
          </a-button>
        </a-tooltip>
      </div>
    </section>

    <a-form layout="vertical" @submit.prevent>
      <a-form-item label="名称" required :validate-status="shown.name ? 'error' : undefined" :help="shown.name" extra="客户端里显示的分组名，例如「AI」「美国」">
        <a-input v-model:value="name" :maxlength="40" placeholder="例如「AI」" class="max-w-[360px]" />
      </a-form-item>
      <a-form-item label="类型" class="mb-0!">
        <ChoiceCardGroup v-model="kind" :columns="2" aria-label="分组类型">
          <ChoiceCard v-for="k in GROUP_KINDS" :key="k.value" :value="k.value" :title="k.label" :description="k.description" />
        </ChoiceCardGroup>
      </a-form-item>
    </a-form>

    <section class="grid gap-2">
      <div>
        <div class="text-body-sm font-500">
          成员
        </div>
        <div class="text-caption text-sy-faint">
          按顺序排列，可以拖动调整。选整台服务器 / 整个外部订阅时，会放入它的所有节点
        </div>
      </div>
      <a-tree-select
        v-model:value="picked"
        :tree-data="tree"
        :tree-default-expanded-keys="tree.map(n => n.key)"
        :show-search="{ treeNodeFilterProp: 'title' }"
        placeholder="添加成员：内置、服务器、外部订阅、其他分组"
        :list-height="320"
        class="w-full"
        aria-label="添加成员"
        @change="addMember"
      />
      <div v-if="!members.length" class="sy-pge-empty text-body-sm text-sy-muted">
        还没有手动加的成员{{ normalizeKeywords(include).length ? '，节点会按下面的名字关键词自动加入' : '。可以从上面添加，或在下面按名字自动加入' }}
      </div>
      <VueDraggable v-else v-model="members" handle=".sy-pge-grip" :animation="150" :disabled="members.length < 2" class="grid gap-1.5">
        <div v-for="(m, i) in members" :key="m.key" class="sy-pge-row" :class="{ 'is-missing': memberLabel(m.ref, lookup).missing }">
          <HolderOutlined class="sy-pge-grip" :class="{ 'opacity-0': members.length < 2 }" aria-label="拖动排序" />
          <span class="sy-pge-text text-body-sm">
            {{ memberLabel(m.ref, lookup).label }}
            <span v-if="memberLabel(m.ref, lookup).hint" class="text-caption text-sy-faint ml-1">{{ memberLabel(m.ref, lookup).hint }}</span>
          </span>
          <span v-if="memberLabel(m.ref, lookup).missing" class="sy-chip sy-chip-bad">已删除</span>
          <a-button type="text" size="small" :aria-label="`移除 ${memberLabel(m.ref, lookup).label}`" @click="removeMember(i)">
            <template #icon>
              <CloseOutlined />
            </template>
          </a-button>
        </div>
      </VueDraggable>
    </section>

    <section class="grid gap-2">
      <div>
        <div class="text-body-sm font-500">
          按名字自动加入
        </div>
        <div class="text-caption text-sy-faint">
          节点名字里含有任一「名字包含」关键词（不分大小写；英文按整词算，「US」不会匹配 Russia），且不含「名字不含」的关键词，就自动排在上面的成员后面。外部订阅更新出新节点时也会自动加入
        </div>
      </div>
      <div class="sy-pge-kw">
        <a-form-item label="名字包含" class="mb-0!" :validate-status="shown.include ? 'error' : undefined" :help="shown.include">
          <a-select v-model:value="include" mode="tags" :open="false" :token-separators="[',', '，']" placeholder="例如 美国、US，回车添加" aria-label="名字包含" />
        </a-form-item>
        <a-form-item label="名字不含" class="mb-0!" :validate-status="shown.exclude ? 'error' : undefined" :help="shown.exclude">
          <a-select v-model:value="exclude" mode="tags" :open="false" :token-separators="[',', '，']" placeholder="例如 过期、剩余流量" aria-label="名字不含" />
        </a-form-item>
      </div>
      <div v-if="normalizeKeywords(include).length" class="sy-pge-preview text-body-sm">
        <div>{{ previewText }}</div>
        <div class="text-caption text-sy-faint mt-1">
          按你已部署、启用中的服务器节点和启用中的外部订阅节点估算。每个订阅用户只拿到他能用的服务器的节点（外部节点要开了「包含外部订阅」），所以实际可能更少
        </div>
      </div>
    </section>

    <div class="sy-pge-sentence text-body-sm">
      <span class="text-sy-faint">客户端里会多一个分组：</span>「{{ name.trim() || '未命名' }}」· {{ kindInfo(kind).label }}
    </div>

    <a-alert v-if="submitted && problems.members" type="error" show-icon :title="problems.members" />
    <a-alert v-if="serverProblems.length" type="error" show-icon title="上次保存时服务器指出的问题">
      <template #description>
        <ul class="m-0 pl-4">
          <li v-for="p in serverProblems" :key="p">
            {{ p }}
          </li>
        </ul>
      </template>
    </a-alert>

    <div class="sy-pge-foot">
      <span class="text-caption text-sy-faint">改动直接用到这个分组，点页面底部「保存并生效」后生效</span>
      <span class="sy-pge-btns">
        <a-button size="small" danger @click="emit('remove')">
          <template #icon>
            <DeleteOutlined />
          </template>
          删除
        </a-button>
        <a-button size="small" type="primary" ghost @click="emit('done')">
          <template #icon>
            <CheckOutlined />
          </template>
          完成
        </a-button>
      </span>
    </div>
  </div>
</template>

<style scoped>
.sy-pge {
  display: grid;
  gap: 16px;
  padding: 16px;
  border: 1px solid var(--sy-accent);
  border-top: 0;
  border-radius: 0 0 var(--sy-radius-md) var(--sy-radius-md);
  background: var(--sy-surface);
  min-width: 0;
}
.sy-pge-empty {
  padding: 12px;
  border: 1px dashed var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  text-align: center;
}
.sy-pge-row {
  display: grid;
  grid-template-columns: 16px minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 8px;
  padding: 4px 4px 4px 8px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-pge-row.is-missing { border-style: dashed; }
.sy-pge-row.is-missing .sy-pge-text { color: var(--sy-faint); text-decoration: line-through; }
.sy-pge-grip { cursor: grab; color: var(--sy-faint); }
.sy-pge-text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sy-pge-kw {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  gap: 12px;
}
.sy-pge-preview {
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  overflow-wrap: anywhere;
}
.sy-pge-sentence {
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  overflow-wrap: anywhere;
}
.sy-pge-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px dashed var(--sy-line);
}
.sy-pge-btns { display: inline-flex; flex-wrap: wrap; gap: 8px; }
@media (max-width: 640px) {
  .sy-pge { padding: 12px; }
  .sy-pge-kw { grid-template-columns: minmax(0, 1fr); }
}
</style>
