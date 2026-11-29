<script setup lang="ts">
import type { Rule } from '@/api/types'
import { EllipsisOutlined, PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, useTemplateRef } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import RuleEditor from '@/components/device/RuleEditor.vue'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import RuleSetsPanel from '@/components/rules/RuleSetsPanel.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useAdvanced } from '@/stores/prefs'
import { inheritsGlobal } from '@/utils/layers'

const globalStore = useGlobalRulesStore()
const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const { rules, loaded, loading, error } = storeToRefs(globalStore)
const advanced = useAdvanced()

onMounted(() => {
  void globalStore.load()
  void devicesStore.load()
  void nodesStore.ensure()
})

// v0.9 tabs: 全局规则 | 我的规则集 (?tab=sets)
const route = useRoute()
const router = useRouter()
type Tab = 'rules' | 'sets'
const tab = computed<Tab>({
  get: () => (route.query.tab === 'sets' ? 'sets' : 'rules'),
  set: (v) => { void router.replace({ query: { ...route.query, tab: v === 'sets' ? 'sets' : undefined } }) },
})
const tabItems = [
  { key: 'rules', label: '全局规则' },
  { key: 'sets', label: '我的规则集' },
]

const editor = useTemplateRef<InstanceType<typeof RuleEditor>>('editor')
const dirty = ref(false)
const saveAction = useAction(async (next: Rule[]) => {
  await globalStore.save(next)
})
useLeaveGuard(dirty)

const optedOut = computed(() => devicesStore.devices.filter(d => !inheritsGlobal(d)))
const inheriting = computed(() => devicesStore.devices.length - optedOut.value.length)

const jsonMode = computed(() => editor.value?.mode === 'json')
const moreItems = computed(() => [
  { key: 'json', label: jsonMode.value ? '回到表单编辑' : '用 JSON 编辑（高级）' },
])
function onMore(e: { key: string | number }) {
  if (e.key === 'json') {
    tab.value = 'rules'
    editor.value?.setMode(jsonMode.value ? 'form' : 'json')
  }
}
function addRule() {
  tab.value = 'rules'
  void Promise.resolve().then(() => editor.value?.focusInput())
}
</script>

<template>
  <PageHeader title="分流规则" sub="对所有设备生效的例外。设备自己的规则优先。">
    <template #primary>
      <a-button type="primary" :disabled="!loaded" @click="addRule">
        <template #icon>
          <PlusOutlined />
        </template>
        添加规则
      </a-button>
    </template>
    <template v-if="advanced" #extra>
      <a-dropdown :menu="{ items: moreItems }" :trigger="['click']" placement="bottomRight" @menu-click="onMore">
        <a-tooltip title="更多">
          <a-button aria-label="更多">
            <template #icon>
              <EllipsisOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </a-dropdown>
    </template>
  </PageHeader>

  <a-tabs v-model:active-key="tab" :items="tabItems" class="sy-gr-tabs" />

  <div v-show="tab === 'sets'" class="min-w-0">
    <RuleSetsPanel v-if="tab === 'sets'" />
  </div>

  <div v-show="tab === 'rules'" class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_320px] items-start">
    <div class="min-w-0">
      <SectionCard v-if="!loaded && error && !loading" title="分流规则加载失败" description="请检查网络或服务状态后重试。">
        <a-button type="primary" @click="globalStore.load()">
          重试
        </a-button>
      </SectionCard>
      <SectionCard v-else-if="!loaded" :loading="true">
        <a-skeleton active />
      </SectionCard>
      <RuleEditor
        v-else
        ref="editor"
        context="global"
        title="全部例外"
        subtitle="从上到下检查，命中第一条就按它走"
        :rules="rules"
        :saving="saveAction.pending.value"
        :mode-toggle="false"
        @save="saveAction.exec"
        @dirty-change="v => (dirty = v)"
      />
    </div>
    <div class="sy-stack min-w-0">
      <SectionCard title="规则怎么生效？" collapsible :default-open="false">
        <MergeOrder current="global" />
      </SectionCard>
      <SectionCard title="哪些设备会用到">
        <div class="text-body-sm mb-2">
          {{ inheriting }} 台设备在用这些规则<template v-if="optedOut.length">
            ，{{ optedOut.length }} 台没有用：
          </template>
          <template v-else>
            。
          </template>
        </div>
        <div v-if="optedOut.length" class="flex flex-wrap gap-1.5">
          <router-link v-for="d in optedOut" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-plain">
            {{ d.name }}
          </router-link>
        </div>
      </SectionCard>
    </div>
  </div>
</template>

<style scoped>
.sy-gr-tabs :deep(.ant-tabs-nav) { margin-bottom: 16px; }
</style>
