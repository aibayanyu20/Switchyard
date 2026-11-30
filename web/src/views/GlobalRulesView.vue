<script setup lang="ts">
import type { Rule, RuleCheckFinding, RuleCheckRef } from '@/api/types'
import { EllipsisOutlined, PlusOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { rulesApi } from '@/api'
import RuleEditor from '@/components/device/RuleEditor.vue'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import RuleCheckPanel from '@/components/rules/RuleCheckPanel.vue'
import RuleSetsPanel from '@/components/rules/RuleSetsPanel.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useAdvanced } from '@/stores/prefs'
import { feedback } from '@/utils/feedback'
import { inheritsGlobal } from '@/utils/layers'
import { fillMissingIds, joinStages, splitStages } from '@/utils/ruleStages'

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

// v0.11: one server list, shown as 前置 (stage 'pre') and 后置; saved together
const stages = computed(() => splitStages(rules.value))
const preEditor = useTemplateRef<InstanceType<typeof RuleEditor>>('preEditor')
const editor = useTemplateRef<InstanceType<typeof RuleEditor>>('editor')
const preDirty = ref(false)
const postDirty = ref(false)
const dirty = computed(() => preDirty.value || postDirty.value)
const count = computed(() => (preEditor.value?.count ?? 0) + (editor.value?.count ?? 0))
const saveAction = useAction(async (next: Rule[]) => {
  await globalStore.save(next)
  void runCheck()
})
useLeaveGuard(dirty)

function saveBoth() {
  const pre = preEditor.value?.collect()
  if (!pre)
    return
  const post = editor.value?.collect()
  if (!post)
    return
  // ids lost while editing one stage in JSON (e.g. after a move) come back from the saved list
  void saveAction.exec(fillMissingIds(joinStages(pre, post), globalStore.rules))
}
function undoBoth() {
  preEditor.value?.undo()
  editor.value?.undo()
}
/** 移到前置 goes to the end of 前置, 移到后置 to the top of 后置: its place among the global rules stays the same */
function moveToPre(r: Rule) {
  preEditor.value?.insert(r, 'bottom')
  feedback.message.success('已移到前置全局规则最后一条，点「保存并生效」后生效')
}
function moveToPost(r: Rule) {
  editor.value?.insert(r, 'top')
  feedback.message.success('已移到后置全局规则第 1 条，点「保存并生效」后生效')
}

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
  const list = at.layer === 'pre' ? stages.value.pre : stages.value.post
  const saved = list[at.index]
  const own = at.layer === 'pre' ? preEditor.value : editor.value
  const other = at.layer === 'pre' ? editor.value : preEditor.value
  const found = (await own?.flashRule(saved?.id ?? 0, at.index)) || (!!saved && await other?.flashRule(saved.id))
  if (!found)
    feedback.message.info('这条规则已被删除（还没保存）')
}

const optedOut = computed(() => devicesStore.devices.filter(d => !inheritsGlobal(d)))
const inheriting = computed(() => devicesStore.devices.length - optedOut.value.length)

const jsonMode = computed(() => editor.value?.mode === 'json' || preEditor.value?.mode === 'json')
const moreItems = computed(() => [
  { key: 'json', label: jsonMode.value ? '回到表单编辑' : '用 JSON 编辑（高级）' },
])
function onMore(e: { key: string | number }) {
  if (e.key === 'json') {
    tab.value = 'rules'
    const m = jsonMode.value ? 'form' : 'json'
    preEditor.value?.setMode(m)
    editor.value?.setMode(m)
  }
}
function addRule() {
  tab.value = 'rules'
  void Promise.resolve().then(() => editor.value?.focusInput())
}
</script>

<template>
  <PageHeader title="分流规则" sub="对所有设备生效的规则。前置规则最先检查，后置规则在设备自己的规则之后。">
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
      <div v-else class="sy-stack">
        <RuleEditor
          ref="preEditor"
          context="global"
          title="前置全局规则"
          subtitle="比每台设备自己的规则、订阅方案都先检查。放所有设备都必须遵守的，比如拦广告、局域网直连。"
          :rules="stages.pre"
          :saving="saveAction.pending.value"
          :mode-toggle="false"
          hide-save-bar
          move-label="移到后置"
          after-text="都没命中时，接着看设备自己的规则、节点规则和后置全局规则"
          empty-text="还没有前置规则，设备自己的规则会先检查。"
          @move="moveToPost"
          @dirty-change="v => (preDirty = v)"
        />
        <RuleEditor
          ref="editor"
          context="global"
          title="后置全局规则"
          subtitle="设备自己的规则和节点规则都没命中时才检查，设备可以用自己的规则覆盖它。"
          :rules="stages.post"
          :saving="saveAction.pending.value"
          :mode-toggle="false"
          hide-save-bar
          move-label="移到前置"
          after-text="都没命中时，用外部订阅自带的规则（如有），最后走每台设备自己的默认出口"
          @move="moveToPre"
          @dirty-change="v => (postDirty = v)"
        />
        <div v-if="jsonMode" class="text-caption color-ant-text-tertiary">
          JSON 里改了条件的规则会当成新规则：设备上「这条不用」的设置对它不再生效。
        </div>
        <UnsavedBar :count="count" :saving="saveAction.pending.value" @undo="undoBoth" @save="saveBoth" />
      </div>
    </div>
    <div class="sy-stack min-w-0">
      <RuleCheckPanel
        v-if="loaded"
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
    </div>
  </div>
</template>

<style scoped>
.sy-gr-tabs :deep(.ant-tabs-nav) { margin-bottom: 16px; }
</style>
