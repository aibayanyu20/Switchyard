<script setup lang="ts">
import type { UserRuleSet } from '@/api/types'
import { DatabaseOutlined, EllipsisOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { ApiError } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { feedback } from '@/utils/feedback'
import { describeCondition } from '@/utils/rules'
import RuleSetEditModal from './RuleSetEditModal.vue'

/** 我的规则集: user rule sets (Settings.ruleSets) that rules reference with 「我的规则集」. */
const store = useRuleSetsStore()
onMounted(() => { void store.load() })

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

async function persist(next: UserRuleSet[], okText: string): Promise<boolean> {
  saving.value = true
  try {
    await store.save(next, { silent: true })
    feedback.message.success(okText)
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
  if (await persist(list, i >= 0 ? '规则集已保存并生效' : '规则集已添加，在规则里选「我的规则集」即可使用'))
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
      description="订阅一个现成的列表（如广告域名），或者自己写一组网站，然后在规则里选「我的规则集」。"
    >
      <template #action>
        <a-button type="primary" :disabled="!store.loaded" @click="openNew">
          添加规则集
        </a-button>
      </template>
    </EmptyState>
    <div v-else class="grid gap-2">
      <div v-for="s in store.ruleSets" :key="s.name" class="sy-rs-row">
        <div class="sy-rs-body" @dblclick="openEdit(s)">
          <div class="sy-rs-title">
            <span class="font-500">{{ s.label || s.name }}</span>
            <span v-if="s.label" class="mono text-caption color-ant-text-tertiary">{{ s.name }}</span>
            <span class="sy-chip" :class="s.kind === 'remote' ? 'sy-chip-accent' : 'sy-chip-ok'">{{ s.kind === 'remote' ? '订阅' : '自己写' }}</span>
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
    </div>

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
</style>
