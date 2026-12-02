<script setup lang="ts">
import type { RuleProfile } from '@/api/types'
import { BranchesOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { ruleProfilesApi } from '@/api'
import EmptyState from '@/components/ui/EmptyState.vue'
import ListSkeleton from '@/components/ui/ListSkeleton.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useDevicesStore } from '@/stores/devices'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { confirm, feedback } from '@/utils/feedback'
import { subTargetLabel } from '@/utils/subscriptions'

/** 规则方案 tab (v0.20 on 分流规则): one rule list for subscribers and devices. v0.18: 新建 / 编辑 open the profile page. */
const router = useRouter()
const store = useSubscriptionsStore()
const relays = useRelaysStore()
const devicesStore = useDevicesStore()
const { profiles, subscribers } = storeToRefs(store)
const loading = ref(false)

onMounted(async () => {
  loading.value = true
  try {
    await Promise.all([store.loadProfiles(), store.loaded.subscribers ? null : store.loadSubscribers(), store.ensureExternals(), relays.ensure(), devicesStore.load()])
  }
  catch {}
  finally {
    loading.value = false
  }
})

const users = computed(() => {
  const m = new Map<number, number>()
  for (const s of subscribers.value) {
    if (s.ruleProfileId)
      m.set(s.ruleProfileId, (m.get(s.ruleProfileId) ?? 0) + 1)
  }
  return m
})
/** v0.20: devices using each profile */
const devicesOf = (p: RuleProfile) => devicesStore.devices.filter(d => d.ruleProfileId === p.id)
const names = { server: (id: number) => relays.byId(id)?.name, ext: store.extName }
/** v0.17: group:<id> targets resolve against that profile's own groups */
const namesOf = (p: RuleProfile) => ({ ...names, group: (id: number) => (p.groups ?? []).find(g => g.id === id)?.name })

function add() {
  void router.push({ name: 'rule-profile-new' })
}
function edit(p: RuleProfile) {
  void router.push({ name: 'rule-profile', params: { id: p.id } })
}
function onSaved() {
  void store.loadProfiles()
  void store.loadSubscribers()
}
async function remove(p: RuleProfile) {
  const devs = devicesOf(p)
  if (devs.length) {
    feedback.message.warning(`「${p.name}」正在被设备 ${devs.map(d => d.name).join('、')} 使用，先在设备的「分流规则」里换掉它`)
    return
  }
  const n = users.value.get(p.id) ?? 0
  if (!(await confirm({ title: `删除「${p.name}」？`, content: n ? `有 ${n} 个订阅用户在用，删除后他们改为不用规则方案（全部走节点选择）。` : '删除后不能恢复。', okText: '删除', danger: true })))
    return
  try {
    await ruleProfilesApi.remove(p.id)
    feedback.message.success('已删除')
    onSaved()
  }
  catch {}
}
</script>

<template>
  <div class="sy-stack">
    <div class="text-body-sm text-sy-muted">
      一个规则方案写清楚哪些网站直连、哪些走代理、走哪台服务器，设备和订阅用户都可以选它。改一次，所有用它的地方一起变（订阅用户下次更新订阅时生效）。
    </div>
    <ListSkeleton v-if="!store.loaded.profiles && loading" :rows="2" variant="row" />
    <EmptyState v-else-if="store.loaded.profiles && !profiles.length" :icon="BranchesOutlined" title="还没有规则方案" description="添加第一个订阅用户时会自动建一个「默认（国内直连）」">
      <template #action>
        <a-button type="primary" @click="add">
          新建规则方案
        </a-button>
      </template>
    </EmptyState>
    <div v-else class="grid gap-3">
      <SectionCard v-for="p in profiles" :key="p.id" :title="p.name" class="sy-rpp-card" @click="edit(p)">
        <template #extra>
          <div class="flex gap-1" @click.stop>
            <a-button size="small" @click="edit(p)">
              编辑
            </a-button>
            <a-button size="small" type="text" danger @click="remove(p)">
              删除
            </a-button>
          </div>
        </template>
        <div class="flex flex-wrap gap-2 text-body-sm">
          <span class="sy-chip">{{ (p.rules ?? []).length }} 条规则</span>
          <span v-if="p.groups?.length" class="sy-chip sy-chip-accent">{{ p.groups.length }} 个自定义分组</span>
          <span class="sy-chip" :class="p.inheritGlobal ? 'sy-chip-ok' : ''">{{ p.inheritGlobal ? (p.excludeGlobal?.length ? `接上全局规则（跳过 ${p.excludeGlobal.length} 条）` : '接上全局规则') : '不接全局规则' }}</span>
          <span class="sy-chip">兜底：{{ subTargetLabel(p.finalTarget, namesOf(p)) }}</span>
          <a-tooltip :title="devicesOf(p).map(d => d.name).join('、') || '在设备的「分流规则」里选用'">
            <span class="sy-chip" :class="devicesOf(p).length ? 'sy-chip-accent' : 'sy-chip-plain'">{{ devicesOf(p).length }} 台设备在用</span>
          </a-tooltip>
          <span class="sy-chip sy-chip-plain">{{ users.get(p.id) ?? 0 }} 个订阅用户在用</span>
        </div>
      </SectionCard>
    </div>
  </div>
</template>

<style scoped>
.sy-rpp-card { cursor: pointer; }
.sy-rpp-card:hover { border-color: var(--sy-line-strong); }
</style>
