<script setup lang="ts">
import type { Rule, RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError, rulesApi } from '@/api'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import LibraryCard from '@/components/rules/LibraryCard.vue'
import RuleSetsPanel from '@/components/rules/RuleSetsPanel.vue'
import RulesWorkbench from '@/components/rules/RulesWorkbench.vue'
import RuleProfilesPanel from '@/components/subscriptions/RuleProfilesPanel.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { confirmOverwrite, feedback } from '@/utils/feedback'
import { inheritsGlobal } from '@/utils/layers'
import { sameSavedRules } from '@/utils/ruleItems'
import { splitStages } from '@/utils/ruleStages'

const globalStore = useGlobalRulesStore()
const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const { rules, loaded, loading, error } = storeToRefs(globalStore)

onMounted(() => {
  void globalStore.load()
  void devicesStore.load()
  void nodesStore.ensure()
})

// v0.9 tabs: 全局规则 | 规则方案 (v0.20, ?tab=profiles) | 规则库 (?tab=sets)
const route = useRoute()
const router = useRouter()
type Tab = 'rules' | 'profiles' | 'sets'
const tab = computed<Tab>({
  get: () => (route.query.tab === 'sets' || route.query.tab === 'profiles' ? route.query.tab : 'rules'),
  set: (v) => { void router.replace({ query: { ...route.query, tab: v === 'rules' ? undefined : v } }) },
})
const tabItems = [
  { key: 'rules', label: '全局规则' },
  { key: 'profiles', label: '规则方案' },
  { key: 'sets', label: '规则库' },
]

const stages = computed(() => splitStages(rules.value))
// v0.16: one workbench for both stages (前置 / 后置 sections; one document in code mode)
const editor = useTemplateRef<InstanceType<typeof RulesWorkbench>>('editor')
const dirty = ref(false)
const rulesProblems = ref<string[]>([])
const saveAction = useAction(async (next: Rule[], base: readonly Rule[]) => {
  try {
    const now = (await rulesApi.getGlobal()).rules ?? []
    if (!sameSavedRules(base, now, 'global')) {
      rules.value = now
      if (!await confirmOverwrite('全局规则'))
        return
    }
    await globalStore.save(next)
    await editor.value?.adopt()
    rulesProblems.value = []
  }
  catch (e) {
    rulesProblems.value = e instanceof ApiError ? e.problems : []
    throw e
  }
  void runCheck()
})
watch(() => JSON.stringify(rules.value), () => {
  rulesProblems.value = []
})
useLeaveGuard(dirty)

// ?view=code|visual (deep link); the workbench may refuse a switch and puts the old value back
const viewQuery = computed<'visual' | 'code' | undefined>({
  get: () => (route.query.view === 'code' ? 'code' : route.query.view === 'visual' ? 'visual' : undefined),
  set: (v) => { void router.replace({ query: { ...route.query, view: v } }) },
})

// ---- 规则体检 ----
const findings = ref<RuleCheckFinding[] | null>(null)
const checking = ref(false)
const checkError = ref('')
async function runCheck() {
  checking.value = true
  checkError.value = ''
  try {
    findings.value = (await rulesApi.checkGlobal()).findings ?? []
  }
  catch {
    checkError.value = '体检失败，请稍后重试'
  }
  finally {
    checking.value = false
  }
}
watch(loaded, (ok) => {
  if (ok && !findings.value && !checking.value)
    void runCheck()
}, { immediate: true })

/** 看这条: at.index is within its stage of the saved list */
async function onJump(at: RuleCheckRef) {
  tab.value = 'rules'
  const stage = at.layer === 'pre' ? 'pre' : ''
  const list = stage === 'pre' ? stages.value.pre : stages.value.post
  const saved = list[at.index]
  await nextTick()
  const found = await editor.value?.flashRule(saved?.id ?? null, at.index, stage)
  if (!found)
    feedback.message.info('这条规则已被删除（还没保存）')
}

/** v0.19 ?rule=<id> (配置拓扑 / 风险检查 「去修改」): flash that saved rule once, then drop it from the URL */
watch(() => [route.query.rule, loaded.value] as const, async ([q, ok]) => {
  const id = Number(q)
  if (!ok || !Number.isInteger(id) || id <= 0)
    return
  const { rule: _drop, ...rest } = route.query
  void router.replace({ query: rest })
  const r = rules.value.find(x => x.id === id)
  if (!r) {
    feedback.message.info('这条规则已被删除')
    return
  }
  const stage = r.stage === 'pre' ? 'pre' : ''
  const list = stage === 'pre' ? stages.value.pre : stages.value.post
  await onJump({ effective: 0, layer: stage === 'pre' ? 'pre' : 'global', index: Math.max(0, list.indexOf(r)), label: '', out: '' })
}, { immediate: true })

const optedOut = computed(() => devicesStore.devices.filter(d => !inheritsGlobal(d)))
const inheriting = computed(() => devicesStore.devices.length - optedOut.value.length)

async function addRule() {
  tab.value = 'rules'
  await nextTick()
  editor.value?.focusInput()
}
</script>

<template>
  <PageHeader title="分流规则" sub="全局规则对所有设备生效；规则方案写好一份，给选它的设备和订阅用户一起用。">
    <template #primary>
      <a-button v-if="tab === 'profiles'" type="primary" @click="router.push({ name: 'rule-profile-new' })">
        <template #icon>
          <PlusOutlined />
        </template>
        新建规则方案
      </a-button>
      <a-button v-else type="primary" :disabled="!loaded" @click="addRule">
        <template #icon>
          <PlusOutlined />
        </template>
        添加规则
      </a-button>
    </template>
  </PageHeader>

  <a-tabs v-model:active-key="tab" :items="tabItems" class="sy-gr-tabs" />

  <div v-show="tab === 'sets'" class="min-w-0">
    <div v-if="tab === 'sets'" class="sy-stack">
      <LibraryCard />
      <RuleSetsPanel />
    </div>
  </div>

  <RuleProfilesPanel v-if="tab === 'profiles'" />

  <div v-show="tab === 'rules'" class="min-w-0">
    <SectionCard v-if="!loaded && error && !loading" title="分流规则加载失败" description="请检查网络或服务状态后重试。">
      <a-button type="primary" @click="globalStore.load()">
        重试
      </a-button>
    </SectionCard>
    <SectionCard v-else-if="!loaded" :loading="true">
      <a-skeleton active />
    </SectionCard>
    <RulesWorkbench
      v-else
      ref="editor"
      v-model:view="viewQuery"
      scope="global"
      stages
      :rules="rules"
      :saving="saveAction.pending.value"
      :server-problems="rulesProblems"
      @save="saveAction.exec"
      @dirty-change="(v: boolean) => (dirty = v)"
    >
      <template #side>
        <RuleCheckPanel
          :findings="findings"
          :loading="checking"
          :error="checkError"
          description="找出被前面规则挡住、永远不会生效的全局规则（只看已保存的）。只做提示，怎么改由你决定。"
          @refresh="runCheck"
          @jump="onJump"
        />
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
      </template>
    </RulesWorkbench>
  </div>
</template>

<style scoped>
.sy-gr-tabs :deep(.ant-tabs-nav) { margin-bottom: 16px; }
</style>
