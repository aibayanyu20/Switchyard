<script setup lang="ts">
import type { UserRuleSet } from '@/api/types'
import { DatabaseOutlined, EllipsisOutlined, ImportOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { ApiError } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useApplyStore } from '@/stores/apply'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { feedback } from '@/utils/feedback'
import { isLegacySet, ruleSetSample, ruleSetSections, SUGGEST_META } from '@/utils/ruleLibrary'
import { describeCondition } from '@/utils/rules'
import ClashImportModal from './ClashImportModal.vue'
import RuleSetEditModal from './RuleSetEditModal.vue'

/** 我的规则集: user rule sets (Settings.ruleSets) that rules reference with 「规则集」. */
const applyStore = useApplyStore()
const store = useRuleSetsStore()
onMounted(() => void store.load())

// ---- v0.11 我的规则库: import Clash rules as a group ----
const importOpen = ref(false)
async function onImport(sets: UserRuleSet[]) {
  if (await persist([...store.ruleSets, ...sets], `已导入 ${sets.length} 个规则集，在规则里选「规则集」即可使用`))
    importOpen.value = false
}
const sections = computed(() => ruleSetSections(store.ruleSets))
async function removeGroup(title: string, sets: UserRuleSet[]) {
  const ok = await feedback.confirm({ title: `删除规则组「${title}」的 ${sets.length} 个规则集？`, content: '还有规则在用其中的规则集时不能删除。', okText: '删除', danger: true })
  if (!ok)
    return
  const drop = new Set(sets.map(s => s.name))
  await persist(store.ruleSets.filter(s => !drop.has(s.name)), `已删除规则组「${title}」`)
}

async function removeLegacy(sets: UserRuleSet[]) {
  const ok = await feedback.confirm({ title: `删除 ${sets.length} 个旧的内置规则集？`, content: '包括你自己往里面加过的网站，删除后不能恢复。还有规则在用其中的规则集时不能删除，请先在那里点「对比并切换」。', okText: '删除', danger: true })
  if (!ok)
    return
  const drop = new Set(sets.map(s => s.name))
  await persist(store.ruleSets.filter(s => !drop.has(s.name)), '旧的内置规则集已删除')
}

const editOpen = ref(false)
const editing = ref<UserRuleSet | null>(null)
const saving = ref(false)
const modal = useTemplateRef<{ close: () => void }>('modal')
const taken = computed(() => store.ruleSets.filter(s => s.name !== editing.value?.name).map(s => s.name))

function openNew() {
  editing.value = null
  editOpen.value = true
}
function openEdit(s: UserRuleSet) {
  editing.value = s
  editOpen.value = true
}

async function persist(next: UserRuleSet[], okText?: string): Promise<boolean> {
  saving.value = true
  try {
    await store.save(next, { silent: true })
    feedback.message.success(okText ?? applyStore.savedText('规则集'))
    return true
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'rule_set_in_use') {
      const refs = Array.isArray(e.body.refs) ? (e.body.refs as string[]) : []
      feedback.modal.warning({
        title: '这个规则集还在被使用',
        content: refs.length ? `请先修改这些规则：${refs.join('、')}` : e.message,
        okText: '知道了',
      })
    }
    else if (e instanceof ApiError) {
      feedback.message.error(e.problems.length ? e.problems.join('；') : e.message)
    }
    return false
  }
  finally {
    saving.value = false
  }
}

async function onSave(s: UserRuleSet) {
  const list = [...store.ruleSets]
  const i = editing.value ? list.findIndex(x => x.name === editing.value!.name) : -1
  if (i >= 0)
    list[i] = s
  else list.push(s)
  if (await persist(list, i >= 0 ? undefined : '规则集已添加，在规则里选「规则集」即可使用'))
    modal.value?.close()
}

async function remove(s: UserRuleSet) {
  const ok = await feedback.confirm({ title: `删除规则集「${s.label || s.name}」？`, content: '还在被规则使用时不能删除。', okText: '删除', danger: true })
  if (ok)
    await persist(store.ruleSets.filter(x => x.name !== s.name), '规则集已删除')
}

function onMenu(s: UserRuleSet, key: string | number) {
  if (key === 'edit')
    openEdit(s)
  else if (key === 'remove')
    void remove(s)
}
const menu = { items: [{ key: 'edit', label: '编辑' }, { type: 'divider' as const }, { key: 'remove', label: '删除', danger: true }] }

function summary(s: UserRuleSet): string {
  if (s.kind === 'remote')
    return s.url ?? ''
  if (isLegacySet(s.name) || s.group)
    return ruleSetSample(s.rules)
  const rules = s.rules ?? []
  if (rules.length === 1)
    return describeCondition(rules[0]!).replace(/时$/, '')
  return `${rules.length} 组条件`
}
const intervalText = (v?: string) => (!v || v === '1d' ? '每天更新' : `每 ${v.replace(/d$/, ' 天').replace(/h$/, ' 小时').replace(/m$/, ' 分钟')}更新`)
</script>

<template>
  <SectionCard title="我的规则集" description="一组域名 / IP 的集合，可以在多条规则里重复使用">
    <template #extra>
      <a-button size="small" :disabled="!store.loaded" @click="importOpen = true">
        <template #icon>
          <ImportOutlined />
        </template>
        导入 Clash 规则
      </a-button>
      <a-button type="primary" size="small" :disabled="!store.loaded" @click="openNew">
        <template #icon>
          <PlusOutlined />
        </template>
        添加规则集
      </a-button>
    </template>

    <a-skeleton v-if="!store.loaded && store.loading" active />
    <EmptyState
      v-else-if="!store.ruleSets.length"
      :icon="DatabaseOutlined"
      title="还没有规则集"
      description="上面的分类不够用时，订阅一个现成的列表，或者自己写一组网站，然后在规则里选「规则集」。"
    >
      <template #action>
        <div class="flex flex-wrap gap-2 justify-center">
          <a-button :disabled="!store.loaded" @click="importOpen = true">
            导入 Clash 规则
          </a-button>
          <a-button type="primary" :disabled="!store.loaded" @click="openNew">
            添加规则集
          </a-button>
        </div>
      </template>
    </EmptyState>
    <div v-else class="grid gap-2">
      <a-alert v-if="store.ruleSets.some(x => x.group)" type="info" show-icon class="mb-1">
        <template #title>
          导入的规则组放在这里不会自动生效。
        </template>
        <template #description>
          要用时，在设备规则、全局规则或规则方案里加一条规则：条件选「规则集」，再选它走哪个出口。多个一起用时，按序号从小到大排列。
        </template>
      </a-alert>
      <template v-for="sec in sections" :key="sec.key">
        <div v-if="sec.title" class="sy-rs-sec">
          <span class="font-500">{{ sec.title }}</span>
          <span class="text-caption color-ant-text-tertiary">{{ sec.sets.length }} 个</span>
          <a v-if="sec.kind === 'legacy'" class="text-caption ml-auto" role="button" tabindex="0" @click="removeLegacy(sec.sets)" @keydown.enter.prevent="removeLegacy(sec.sets)">全部删除</a>
          <a v-else-if="sec.kind === 'group'" class="text-caption ml-auto" role="button" tabindex="0" @click="removeGroup(sec.title, sec.sets)" @keydown.enter.prevent="removeGroup(sec.title, sec.sets)">删除整组</a>
        </div>
        <div v-for="s in sec.sets" :key="s.name" class="sy-rs-row">
          <div class="sy-rs-body" @dblclick="openEdit(s)">
            <div class="sy-rs-title">
              <span class="font-500">{{ s.label || s.name }}</span>
              <span v-if="s.label" class="mono text-caption color-ant-text-tertiary">{{ s.name }}</span>
              <template v-if="s.group">
                <span class="sy-chip sy-chip-signal">#{{ s.order }} · {{ s.origin }}</span>
                <span v-if="s.suggest" class="sy-chip" :class="`sy-chip-${SUGGEST_META[s.suggest].tone}`">{{ SUGGEST_META[s.suggest].text }}</span>
              </template>
              <span v-else class="sy-chip" :class="s.kind === 'remote' ? 'sy-chip-accent' : 'sy-chip-ok'">{{ s.kind === 'remote' ? '订阅' : '自己写' }}</span>
            </div>
            <div class="text-caption color-ant-text-tertiary sy-rs-sum" :class="{ mono: s.kind === 'remote' }">
              {{ summary(s) }}
            </div>
            <div v-if="s.kind === 'remote'" class="sy-rs-meta text-caption color-ant-text-tertiary">
              <span>{{ intervalText(s.updateInterval) }}</span>
              <span>· 下载走</span>
              <OutboundTag v-if="s.detour" :value="s.detour" />
              <span v-else>系统设置的线路</span>
            </div>
            <div v-if="s.note" class="text-caption color-ant-text-secondary">
              {{ s.note }}
            </div>
          </div>
          <a-dropdown :menu="menu" :trigger="['click']" placement="bottomRight" @menu-click="(e: { key: string | number }) => onMenu(s, e.key)">
            <a-button type="text" size="small" aria-label="更多操作" :loading="saving">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-dropdown>
        </div>
      </template>
    </div>

    <ClashImportModal v-model:open="importOpen" :saving="saving" @import="onImport" />
    <RuleSetEditModal ref="modal" v-model:open="editOpen" :set="editing" :taken="taken" @save="onSave" />
  </SectionCard>
</template>

<style scoped>
.sy-rs-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  align-items: start;
  gap: 8px;
  padding: 10px 8px 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-rs-body { display: grid; gap: 2px; min-width: 0; }
.sy-rs-title { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
.sy-rs-sum { overflow-wrap: anywhere; }
.sy-rs-meta { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; }
.sy-rs-sec { display: flex; align-items: baseline; gap: 8px; margin-top: 8px; padding: 0 2px; }
</style>
