<script setup lang="ts">
import type { RequestItem, RequestKind, RequestList, RequestLogSettings, RequestSite } from '@/api'
import type { RequestDecision } from '@/utils/requests'
import { InboxOutlined, SettingOutlined } from '@antdv-next/icons'
import { computed, onBeforeUnmount, onMounted, ref, shallowRef } from 'vue'
import { requestsApi } from '@/api'
import RequestPreviewDialog from '@/components/requests/RequestPreviewDialog.vue'
import RequestRuleDialog from '@/components/requests/RequestRuleDialog.vue'
import RequestSettingsDialog from '@/components/requests/RequestSettingsDialog.vue'
import EmptyState from '@/components/ui/EmptyState.vue'
import LoadError from '@/components/ui/LoadError.vue'
import PageHeader from '@/components/ui/PageHeader.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useAction } from '@/composables/useAsync'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { relativeTime } from '@/utils/cards'
import { feedback } from '@/utils/feedback'
import { formatTime } from '@/utils/format'
import { covered, filterSites, kindMeta, MAX_DECISIONS, putDecision, REQUEST_KINDS, siteKey, siteReason } from '@/utils/requests'
import { subTargetLabel } from '@/utils/subscriptions'

/**
 * v0.25 待处理请求: sites of the chosen devices that no rule matched, that a rule blocked or that
 * could not be reached. Decisions are collected and applied together.
 */
const POLL_MS = 10_000

const nodes = useNodesStore()
const relays = useRelaysStore()
const subs = useSubscriptionsStore()
const globalRules = useGlobalRulesStore()
const devices = useDevicesStore()

const list = shallowRef<RequestList | null>(null)
const failed = ref<string | null>(null)
/** no connection to sing-box for a while: it is gone for a few seconds after every apply */
const SILENT_MS = 15_000
const silent = ref(false)
let silentSince = 0
const loading = ref(false)
let seq = 0
async function load(quiet = false) {
  const my = ++seq
  loading.value = !quiet
  try {
    const l = await requestsApi.list(true)
    if (my === seq) {
      list.value = l
      silentSince = l.reading ? 0 : silentSince || Date.now()
      silent.value = silentSince > 0 && Date.now() - silentSince >= SILENT_MS
      failed.value = null
    }
  }
  catch (e) {
    if (my === seq)
      failed.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    if (my === seq)
      loading.value = false
  }
}
let timer: number | undefined
onMounted(() => {
  void load()
  void nodes.ensure().catch(() => {})
  void relays.ensure()
  void subs.ensureExternals()
  void subs.ensureProfiles()
  timer = window.setInterval(() => {
    if (!document.hidden && list.value?.settings.enabled)
      void load(true)
  }, POLL_MS)
})
onBeforeUnmount(() => window.clearInterval(timer))

// ---- filter ----
const kind = ref<RequestKind | 'all'>('all')
const deviceId = ref<number | null>(null)
/** name of the chosen device: it stays in the filter when its last line is gone */
const deviceName = ref('')
const q = ref('')
const ips = ref(false)
const sites = computed(() => list.value?.sites ?? [])
const shown = computed(() => filterSites(sites.value, { kind: kind.value, deviceId: deviceId.value, q: q.value, ips: ips.value }))
const ipCount = computed(() => filterSites(sites.value, { kind: kind.value, deviceId: deviceId.value, q: q.value, ips: true }).filter(x => x.isIp).length)
const onlyIps = computed(() => !ips.value && ipCount.value > 0)
const kindOptions = computed(() => [
  { value: 'all', label: '全部' },
  ...REQUEST_KINDS.map(k => ({ value: k.key, label: `${k.label} ${filterSites(sites.value, { kind: k.key, deviceId: deviceId.value, q: q.value, ips: ips.value }).length}` })),
])
const deviceOptions = computed(() => {
  const names = new Map(sites.value.map(x => [x.deviceId, x.deviceName]))
  if (deviceId.value !== null && !names.has(deviceId.value))
    names.set(deviceId.value, deviceName.value)
  return [{ value: -1, label: '所有设备' }, ...[...names].map(([value, label]) => ({ value, label }))]
})
function pickDevice(v: number) {
  deviceName.value = deviceOptions.value.find(o => o.value === v)?.label ?? ''
  deviceId.value = v < 0 ? null : v
}

// ---- decisions ----
const decisions = shallowRef<RequestDecision[]>([])
const decided = computed(() => new Map(decisions.value.map(d => [d.key, d])))
useLeaveGuard(computed(() => decisions.value.length > 0), { title: '有规则还没生效', content: '离开后，这些还没保存的选择会丢失。' })

const ruleOpen = ref(false)
const current = shallowRef<RequestSite | null>(null)
function openRule(x: RequestSite) {
  if (decisions.value.length >= MAX_DECISIONS && !decided.value.has(siteKey(x))) {
    feedback.message.warning(`一次最多处理 ${MAX_DECISIONS} 个网站，请先点「预览并生效」`)
    return
  }
  current.value = x
  ruleOpen.value = true
}
function onDecide(item: RequestItem, text: string, to: string, exit: string) {
  if (!current.value)
    return
  const r = putDecision(decisions.value, { key: siteKey(current.value), item, text, list: to, exit })
  decisions.value = r.list
  if (r.changed)
    feedback.message.info(`同一份规则里一个网站只能有一个出口，另外 ${r.changed} 处也改成了这个选择`)
}
function undo(key: string) {
  decisions.value = decisions.value.filter(d => d.key !== key)
}

const previewOpen = ref(false)
function onApplied(done: RequestDecision[]) {
  decisions.value = decisions.value.filter(d => !done.includes(d))
  void load(true)
  // the rules are on the server now: refresh the cached copies the editors start from
  void subs.loadProfiles().catch(() => {})
  void globalRules.load()
  void devices.load()
}

function exitName(t: string, profileId?: number): string {
  if (profileId === undefined)
    return nodes.label(t)
  return subTargetLabel(t, {
    server: id => relays.relays.find(r => r.id === id)?.name,
    ext: subs.extName,
    group: id => subs.profiles.find(p => p.id === profileId)?.groups.find(g => g.id === id)?.name,
  })
}

// ---- ignore / clear ----
const { exec: ignore } = useAction(async (x: RequestSite) => {
  await requestsApi.ignore([x.site])
  decisions.value = decisions.value.filter(d => !d.key.endsWith(`|${x.site}`))
  feedback.message.success(`不再显示 ${x.site}`)
  await load(true)
})
const { exec: unignore } = useAction(async (site: string) => {
  await requestsApi.unignore(site)
  await load(true)
})
const { exec: clear } = useAction(async () => {
  const label = kind.value === 'all' ? '全部记录' : `「${kindMeta(kind.value).label}」的记录`
  const stays = (d: RequestDecision) => kind.value !== 'all' && d.item.kind !== kind.value
  const n = decisions.value.filter(d => !stays(d)).length
  if (!await feedback.confirm({ title: `清空${label}？`, content: `所有设备的这些记录都会删除，${n ? `${n} 处还没生效的选择也会放弃，` : ''}已经生效的规则不受影响。网站再被访问时会重新出现。`, okText: '清空', danger: true }))
    return
  await requestsApi.clear(kind.value === 'all' ? undefined : kind.value)
  decisions.value = decisions.value.filter(stays)
  await load(true)
})

const settingsOpen = ref(false)
const losing = (s: RequestLogSettings) => decisions.value.filter(d => !covered(s, d.item.deviceId)).length
function onSettingsSaved(s: RequestLogSettings) {
  decisions.value = decisions.value.filter(d => covered(s, d.item.deviceId))
  deviceId.value = null
  void load(true)
}
</script>

<template>
  <PageHeader title="待处理请求" sub="没有规则、被拦截或打不开的网站都在这里，由你决定加到哪条规则。">
    <template v-if="list?.settings.enabled" #extra>
      <a-button :disabled="!sites.length" @click="clear">
        清空
      </a-button>
      <a-button @click="settingsOpen = true">
        <template #icon>
          <SettingOutlined />
        </template>
        记录设置
      </a-button>
    </template>
  </PageHeader>

  <LoadError v-if="!list && failed" :message="failed" :loading="loading" @retry="load()" />
  <SectionCard v-else-if="!list" loading>
    <a-skeleton active />
  </SectionCard>
  <EmptyState
    v-else-if="!list.settings.enabled"
    framed
    :icon="InboxOutlined"
    title="还没有开始记录"
    description="打开后，选中的设备访问没有规则、被拦截或打不开的网站时，会列在这里。只记录域名、次数和时间，7 天没再出现就删除。"
  >
    <template #action>
      <a-button type="primary" @click="settingsOpen = true">
        选择设备并开始
      </a-button>
    </template>
  </EmptyState>
  <div v-else class="sy-stack">
    <a-alert v-if="failed" type="warning" show-icon title="刷新失败，显示的是上一次的内容" />
    <a-alert v-else-if="silent" type="warning" show-icon title="sing-box 没有运行或正在重启，暂时收不到新的请求" />
    <a-alert v-if="list.truncated" type="info" show-icon title="只显示最近的 500 个网站和 200 个 IP。先处理或清空一部分，其余的就会出现。" />

    <div class="sy-rq-bar">
      <a-segmented v-model:value="kind" :options="kindOptions" aria-label="类型" />
      <a-select :value="deviceId ?? -1" class="sy-rq-device" :options="deviceOptions" aria-label="设备" @update:value="v => pickDevice(Number(v))" />
      <a-input v-model:value="q" class="sy-rq-search" allow-clear placeholder="搜索域名" aria-label="搜索域名" />
      <a-checkbox v-if="ipCount || ips" v-model:checked="ips">
        显示纯 IP（{{ ipCount }}）
      </a-checkbox>
    </div>

    <EmptyState
      v-if="!shown.length"
      framed
      tone="ok"
      :icon="InboxOutlined"
      :title="!sites.length ? '没有待处理的请求' : onlyIps ? '没有待处理的域名' : '没有符合条件的请求'"
      :description="!sites.length ? '设备访问新网站后，大约半分钟内会出现在这里。' : onlyIps ? `另有 ${ipCount} 个没有域名的纯 IP，勾选上面的「显示纯 IP」可以查看。` : '换个类型、设备或搜索词试试。'"
    />
    <SectionCard v-else>
      <ul class="sy-rq-list">
        <li v-for="x in shown" :key="siteKey(x)" class="sy-rq-row">
          <div class="sy-rq-main">
            <div class="sy-rq-title">
              <span class="mono sy-break font-500">{{ x.site }}</span>
              <span class="sy-chip" :class="`sy-chip-${kindMeta(x.kind).tone}`">{{ kindMeta(x.kind).label }}</span>
              <span v-if="x.category" class="sy-chip sy-chip-plain">{{ x.category.label }}</span>
            </div>
            <div class="text-body-sm text-sy-muted sy-break">
              {{ x.deviceName }}<template v-if="!x.deviceId && x.source">
                {{ x.source }}
              </template> · {{ siteReason(x) }}<template v-if="x.kind !== 'blocked' && x.outbound && x.outbound !== 'block'">
                · {{ nodes.label(x.outbound) }}
              </template>
            </div>
            <div class="text-caption text-sy-faint">
              {{ x.hits }} 次 · <span :title="formatTime(x.lastSeen)">{{ relativeTime(x.lastSeen) }}</span>
              <span v-if="x.hostCount === 1 && x.hosts[0]?.host !== x.site" class="mono sy-break">· {{ x.hosts[0]?.host }}</span>
              <a-popover v-else-if="x.hostCount > 1" trigger="click" placement="bottomLeft">
                <template #content>
                  <ul class="sy-rq-hosts">
                    <li v-for="h in x.hosts" :key="h.host">
                      <span class="mono sy-break">{{ h.host }}</span>
                      <span class="text-sy-faint">{{ h.hits }} 次</span>
                    </li>
                    <li v-if="x.hostCount > x.hosts.length" class="text-sy-faint">
                      还有 {{ x.hostCount - x.hosts.length }} 个
                    </li>
                  </ul>
                </template>
                <a-button type="link" size="small" class="sy-rq-more">
                  {{ x.hostCount }} 个域名
                </a-button>
              </a-popover>
            </div>
            <div v-if="decided.get(siteKey(x))" class="text-body-sm sy-rq-decided sy-break">
              待生效 · {{ decided.get(siteKey(x))!.text }}
              <a-button type="link" size="small" class="sy-rq-more" @click="undo(siteKey(x))">
                撤销
              </a-button>
            </div>
          </div>
          <div class="sy-rq-actions">
            <a-button size="small" type="text" @click="ignore(x)">
              忽略
            </a-button>
            <a-button size="small" :aria-label="`把 ${x.site} 加入规则`" @click="openRule(x)">
              {{ decided.has(siteKey(x)) ? '修改' : x.kind === 'blocked' ? '放行或改出口' : '加入规则' }}
            </a-button>
          </div>
        </li>
      </ul>
    </SectionCard>

    <SectionCard v-if="list.ignored.length" :title="`已忽略的网站（${list.ignored.length}）`" collapsible :default-open="false">
      <ul class="sy-rq-ignored">
        <li v-for="s in list.ignored" :key="s">
          <span class="mono sy-break">{{ s }}</span>
          <a-button type="link" size="small" @click="unignore(s)">
            恢复
          </a-button>
        </li>
      </ul>
    </SectionCard>
  </div>

  <UnsavedBar :count="decisions.length" :saving="false" save-text="预览并生效" @undo="decisions = []" @save="previewOpen = true" />

  <RequestRuleDialog :key="current ? siteKey(current) : ''" v-model:open="ruleOpen" :site="current" :current="current ? decided.get(siteKey(current))?.item : undefined" :exit-name="exitName" @decide="onDecide" />
  <RequestPreviewDialog v-model:open="previewOpen" :decisions="decisions" :exit-name="exitName" @remove="undo" @applied="onApplied" />
  <RequestSettingsDialog v-if="list" v-model:open="settingsOpen" :settings="list.settings" :losing="losing" @saved="onSettingsSaved" />
</template>

<style scoped>
.sy-rq-bar { display: flex; flex-wrap: wrap; align-items: center; gap: 10px 12px; }
.sy-rq-bar :deep(.ant-segmented) { max-width: 100%; overflow-x: auto; }
.sy-rq-device { width: 160px; }
.sy-rq-search { width: 200px; }
.sy-rq-list, .sy-rq-ignored, .sy-rq-hosts { margin: 0; padding: 0; list-style: none; }
.sy-rq-row { display: flex; align-items: center; gap: 12px; padding: 12px 0; border-top: 1px solid var(--sy-line); }
.sy-rq-row:first-child { border-top: 0; padding-top: 0; }
.sy-rq-row:last-child { padding-bottom: 0; }
.sy-rq-main { flex: 1; min-width: 0; display: grid; gap: 2px; }
.sy-rq-title { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
.sy-rq-actions { display: flex; flex: none; gap: 4px; }
.sy-rq-more { height: auto; padding: 0 4px; font-size: inherit; }
.sy-rq-decided { color: var(--sy-accent); }
.sy-rq-hosts { display: grid; gap: 4px; max-width: min(420px, 80vw); max-height: 300px; overflow-y: auto; }
.sy-rq-hosts li, .sy-rq-ignored li { display: flex; justify-content: space-between; gap: 16px; }
.sy-rq-ignored li { align-items: center; padding: 2px 0; }
@media (max-width: 767px) {
  .sy-rq-row { flex-wrap: wrap; }
  .sy-rq-main { flex-basis: 100%; }
  .sy-rq-actions { margin-left: auto; }
  .sy-rq-device, .sy-rq-search { flex: 1 1 140px; width: auto; }
}
</style>
