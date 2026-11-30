<script setup lang="ts">
import type { ExternalSub, ExtGroup, ExtRule } from '@/api/types'
import { computed, ref, shallowRef, watch } from 'vue'
import { externalSubsApi } from '@/api'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { feedback } from '@/utils/feedback'
import { viaChips } from '@/utils/fetchVia'
import { hostPort } from '@/utils/format'
import { describeCondition } from '@/utils/rules'
import { subTargetLabel } from '@/utils/subscriptions'
import SubTargetSelect from './SubTargetSelect.vue'

/** 外部订阅详情: 节点 / 规则 (read-only: original → converted) / 策略组对照 (editable). */
const props = defineProps<{ sub: ExternalSub | null }>()
const open = defineModel<boolean>('open', { required: true })

const mobile = useMediaQuery('(max-width: 767px)')
const nodesStore = useNodesStore()
const relays = useRelaysStore()
const ruleSets = useRuleSetsStore()
const subs = useSubscriptionsStore()
const tab = ref<'nodes' | 'rules' | 'groups'>('nodes')
const rules = shallowRef<ExtRule[]>([])
const groups = ref<ExtGroup[]>([])
const draft = ref<Record<string, string>>({})
const loading = ref(false)
const saving = ref(false)
const onlyIssues = ref(false)

async function load() {
  const s = props.sub
  if (!s)
    return
  loading.value = true
  try {
    const r = await externalSubsApi.rules(s.id)
    rules.value = r.rules ?? []
    groups.value = r.groups ?? []
    draft.value = Object.fromEntries(groups.value.map(g => [g.name, g.auto ? '' : g.target]))
  }
  catch {}
  finally {
    loading.value = false
  }
}
watch(open, (v) => {
  if (v) {
    tab.value = 'nodes'
    onlyIssues.value = false
    void load()
    void nodesStore.load()
    void relays.ensure()
    void ruleSets.ensure()
  }
})

const nodes = computed(() => nodesStore.nodes.filter(n => n.extSubId === props.sub?.id))
const names = { server: (id: number) => relays.byId(id)?.name, ext: subs.extName }
const shownRules = computed(() => onlyIssues.value ? rules.value.filter(r => !r.match || r.warning) : rules.value)
const groupDirty = computed(() => groups.value.some(g => (draft.value[g.name] ?? '') !== (g.auto ? '' : g.target)))
const ruleUse = computed(() => {
  const m = new Map<string, number>()
  for (const r of rules.value)
    m.set(r.group, (m.get(r.group) ?? 0) + 1)
  return m
})

async function saveGroups() {
  const s = props.sub
  if (!s)
    return
  saving.value = true
  try {
    const r = await externalSubsApi.saveGroups(s.id, { ...draft.value })
    groups.value = r.groups ?? []
    draft.value = Object.fromEntries(groups.value.map(g => [g.name, g.auto ? '' : g.target]))
    feedback.message.success('策略组对照已保存')
    void load()
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <a-drawer v-model:open="open" :title="sub?.name ?? ''" :size="mobile ? '100%' : 720" :placement="mobile ? 'bottom' : 'right'" destroy-on-hidden>
    <template v-if="sub">
      <div class="sy-stack">
        <a-segmented
          :value="tab"
          block
          :options="[
            { label: `节点 ${nodes.length}`, value: 'nodes' },
            { label: `规则 ${sub.ruleCount}`, value: 'rules' },
            { label: '策略组对照', value: 'groups' },
          ]"
          @change="(v: unknown) => (tab = v as 'nodes' | 'rules' | 'groups')"
        />

        <template v-if="tab === 'nodes'">
          <div class="text-caption text-sy-faint">
            节点跟着订阅自动更新。这里只能看；改名、停用请到「节点」页。
          </div>
          <div v-if="viaChips(sub, relays.relays).length" class="sy-row flex-wrap text-caption">
            <span v-for="c in viaChips(sub, relays.relays)" :key="c" class="sy-chip sy-chip-accent">{{ c }}</span>
            <span class="text-sy-faint">在「编辑」里修改</span>
          </div>
          <a-empty v-if="!nodes.length" description="这个订阅还没有导入节点" />
          <ul v-else class="sy-esd-list">
            <li v-for="n in nodes" :key="n.id" class="sy-esd-node" :class="{ 'is-off': !n.enabled }">
              <div class="min-w-0">
                <div class="text-body-sm font-500 truncate">
                  {{ n.name }}
                </div>
                <div class="text-caption text-sy-faint mono truncate">
                  {{ n.protocol }} · {{ hostPort(n.server, n.port) }}
                </div>
              </div>
              <span v-if="n.extRemoved" class="sy-chip sy-chip-warn">已从订阅移除</span>
              <span v-else-if="!n.enabled" class="sy-chip">已停用</span>
              <LatencyBadge :ms="n.latencyMs" />
            </li>
          </ul>
          <router-link :to="{ name: 'nodes' }" class="text-body-sm">
            去「节点」页
          </router-link>
        </template>

        <template v-else-if="tab === 'rules'">
          <div class="flex flex-wrap items-center gap-2">
            <span class="text-caption text-sy-faint">机场订阅里的原始规则和换算结果。只读：要改去向，请到「策略组对照」。</span>
            <span class="flex-1" />
            <a-checkbox v-model:checked="onlyIssues">
              <span class="text-caption">只看有问题的</span>
            </a-checkbox>
          </div>
          <a-skeleton v-if="loading && !rules.length" active />
          <a-empty v-else-if="!shownRules.length" :description="sub.importRules ? '没有规则' : '没有导入规则（编辑里可以打开「导入规则」）'" />
          <div v-else class="grid gap-1.5">
            <div v-for="r in shownRules" :key="r.id" class="sy-esd-rule" :class="{ 'is-skip': !r.match }">
              <div class="mono text-caption sy-break">
                {{ r.raw }}
              </div>
              <div class="flex flex-wrap items-center gap-x-2 gap-y-1 text-caption">
                <span v-if="r.match" class="text-sy-ok">已换算</span>
                <span v-else class="text-sy-bad">跳过</span>
                <span v-if="r.match" class="text-sy-muted min-w-0 truncate">{{ describeCondition(r.match, ruleSets.label) }}</span>
                <span class="flex-1" />
                <span class="sy-chip">{{ r.group }}</span>
                <span class="text-sy-faint">→</span>
                <span class="sy-chip sy-chip-accent">{{ subTargetLabel(r.target, names) }}</span>
              </div>
              <div v-if="r.warning" class="text-caption text-sy-warn">
                {{ r.warning }}
              </div>
            </div>
          </div>
        </template>

        <template v-else>
          <div class="text-caption text-sy-faint">
            机场的每个策略组，在你的订阅里对应走哪里。「自动」= 按组里的成员猜（全是 DIRECT 就直连，全是 REJECT 就拒绝，其余走这个外部订阅的节点）。
          </div>
          <a-skeleton v-if="loading && !groups.length" active />
          <a-empty v-else-if="!groups.length" description="没有策略组" />
          <div v-else class="grid gap-2">
            <div v-for="g in groups" :key="g.name" class="sy-esd-group">
              <div class="min-w-0">
                <div class="text-body-sm font-500 truncate">
                  {{ g.name }}
                </div>
                <div class="text-caption text-sy-faint">
                  {{ ruleUse.get(g.name) ?? 0 }} 条规则<template v-if="g.name === sub.finalGroup">
                    · 兜底
                  </template><template v-if="g.hint">
                    · {{ g.hint }}
                  </template><template v-if="g.auto">
                    · 自动：{{ subTargetLabel(g.target, names) }}
                  </template>
                </div>
              </div>
              <SubTargetSelect v-model:value="draft[g.name]!" allow-auto size="small" />
            </div>
          </div>
          <div v-if="groups.length" class="flex justify-end">
            <a-button type="primary" :disabled="!groupDirty" :loading="saving" @click="saveGroups">
              保存对照
            </a-button>
          </div>
        </template>
      </div>
    </template>
  </a-drawer>
</template>

<style scoped>
.sy-esd-list { margin: 0; padding: 0; list-style: none; display: grid; gap: 6px; }
.sy-esd-node {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-esd-node.is-off { opacity: .6; }
.sy-esd-rule {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-esd-rule.is-skip { background: var(--sy-sunken); }
.sy-esd-group {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(160px, 240px);
  align-items: center;
  gap: 12px;
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
@media (max-width: 640px) {
  .sy-esd-group { grid-template-columns: minmax(0, 1fr); }
}
</style>
