<script setup lang="ts">
import type { Relay, ServerExtras, ServerInfo } from '@/api/types'
import type { QuotaFormValue } from '@/utils/traffic'
import { computed, ref, toRef, watch } from 'vue'
import { ApiError, serverExtrasApi, serversApi } from '@/api'
import DeployProgress from '@/components/relays/DeployProgress.vue'
import TrafficQuotaForm from '@/components/traffic/TrafficQuotaForm.vue'
import LatencyBadge from '@/components/ui/LatencyBadge.vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { formatTime } from '@/utils/format'
import { exitDnsLabel } from '@/utils/exitDns'
import { emptyServerInfo } from '@/utils/serverInfo'
import { quotaFormOf, quotaFormProblem } from '@/utils/traffic'
import { formatFingerprint, nodesViaRelay, relayDisplayAddress, relayStatusMeta } from '@/utils/relay'
import { hasRelayRole, isExitServer, securityGroupAlert, serverDisplayAddress, serverErrorHelp } from '@/utils/servers'
import ExitDnsField from './ExitDnsField.vue'
import GeneratedNodesList from './GeneratedNodesList.vue'
import ServerInfoForm from './ServerInfoForm.vue'

/** 服务器详情: 概况 / 出口协议 / 中转 / 最近任务. Changes that need a redeploy mark 「有改动未部署」. */
const props = defineProps<{ server: Relay | null, tab?: string }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{
  protocols: []
  deploy: []
  share: [nodeId: number, name: string]
  nodes: []
}>()

const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
const mobile = useMediaQuery('(max-width: 767px)')
const active = ref('overview')
watch(open, (o) => {
  if (o) {
    active.value = props.tab || 'overview'
    error.value = null
    void nodesStore.ensure()
  }
})

const s = computed(() => props.server)
const exit = computed(() => (s.value ? isExitServer(s.value) : false))
const relayRole = computed(() => (s.value ? hasRelayRole(s.value) && s.value.roleRelay !== false : false))
const chained = computed(() => (s.value ? nodesViaRelay(nodesStore.nodes, s.value.id).filter(n => n.serverId !== s.value!.id) : []))
const viaChoices = computed(() => relaysStore.relays
  .filter(r => s.value && r.id !== s.value.id && hasRelayRole(r))
  .map(r => ({ value: r.id, label: `${r.name}（${relayStatusMeta(r.status).label}）` })))
const { job, cancel } = useRelayJob(toRef(() => props.server?.activeJobId ?? null))

const busy = ref('')
const error = ref<{ code: string, error: string } | null>(null)

async function patch(what: string, body: Parameters<typeof serversApi.update>[1]) {
  if (!s.value)
    return
  busy.value = what
  error.value = null
  try {
    const res = await serversApi.update(s.value.id, body)
    relaysStore.upsert(res.server)
    if ('viaRelayId' in body || 'roleRelay' in body)
      void nodesStore.load()
  }
  catch (e) {
    error.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e) }
  }
  finally {
    busy.value = ''
  }
}

// ---- v0.13 出口 DNS ----
const dnsDraft = ref('')
const dnsField = ref<InstanceType<typeof ExitDnsField> | null>(null)
// same reset rule as the info draft: open / another server, never a re-poll
watch([() => open.value, () => s.value?.id], () => {
  dnsDraft.value = s.value?.exitDns ?? ''
}, { immediate: true })
const dnsDirty = computed(() => dnsDraft.value.trim() !== (s.value?.exitDns ?? ''))
async function saveDns() {
  if (dnsField.value?.problem)
    return
  const v = dnsDraft.value.trim()
  await patch('dns', { exitDns: v })
  if (!error.value)
    dnsDraft.value = v
}

// ---- v0.11 购买与到期 ----
const infoDraft = ref<ServerInfo>(emptyServerInfo())
const infoSaved = ref(false)
function resetInfo() {
  infoDraft.value = { ...emptyServerInfo(), ...(s.value?.info ?? {}) }
}
// reset only when the drawer opens or shows another server: the relays store
// re-polls every 15 s with fresh objects, which must not wipe unsaved edits
watch([() => open.value, () => s.value?.id], () => {
  resetInfo()
  infoSaved.value = false
}, { immediate: true })
const infoDirty = computed(() => JSON.stringify(infoDraft.value) !== JSON.stringify({ ...emptyServerInfo(), ...(s.value?.info ?? {}) }))
async function saveInfo() {
  if (!s.value)
    return
  busy.value = 'info'
  error.value = null
  try {
    const res = await serversApi.saveInfo(s.value.id, infoDraft.value)
    relaysStore.upsert(res.server)
    // the server prop only updates on the next render: rebuild from the response
    infoDraft.value = { ...emptyServerInfo(), ...(res.server.info ?? {}) }
    infoSaved.value = true
  }
  catch (e) {
    error.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e) }
  }
  finally {
    busy.value = ''
  }
}

// ---- v0.16 流量额度 (server extras: quota, 计费方式, 提醒阈值, 重置日) ----
const extras = ref<ServerExtras | null>(null)
const quotaDraft = ref<QuotaFormValue>(quotaFormOf(null))
const quotaSavedJson = ref('')
const quotaSaved = ref(false)
const quotaLoadFailed = ref(false)
watch([() => open.value, () => s.value?.id], async ([o, id]) => {
  extras.value = null
  quotaSaved.value = false
  quotaLoadFailed.value = false
  quotaDraft.value = quotaFormOf(null)
  quotaSavedJson.value = JSON.stringify(quotaDraft.value)
  if (!o || !id)
    return
  try {
    const all = await serverExtrasApi.list()
    if (s.value?.id !== id)
      return
    extras.value = all?.[String(id)] ?? null
    quotaDraft.value = quotaFormOf(extras.value)
    quotaSavedJson.value = JSON.stringify(quotaDraft.value)
  }
  catch {
    quotaLoadFailed.value = true
  }
}, { immediate: true })
const quotaDirty = computed(() => JSON.stringify(quotaDraft.value) !== quotaSavedJson.value)
const quotaProblem = computed(() => quotaFormProblem(quotaDraft.value))
async function saveQuota() {
  if (!s.value || quotaProblem.value)
    return
  busy.value = 'quota'
  error.value = null
  try {
    const saved = await serverExtrasApi.save(s.value.id, {
      trafficQuotaGb: quotaDraft.value.quotaGb,
      trafficResetDay: quotaDraft.value.resetDay,
      trafficMode: quotaDraft.value.trafficMode,
      warnPercents: quotaDraft.value.warnPercents,
    })
    extras.value = saved ?? extras.value
    quotaDraft.value = quotaFormOf(saved ?? quotaDraft.value)
    quotaSavedJson.value = JSON.stringify(quotaDraft.value)
    quotaSaved.value = true
  }
  catch (e) {
    error.value = { code: e instanceof ApiError ? e.code : '', error: e instanceof ApiError && e.problems.length ? e.problems.join('；') : e instanceof Error ? e.message : String(e) }
  }
  finally {
    busy.value = ''
  }
}

const tabItems = computed(() => [
  { key: 'overview', label: '概况' },
  { key: 'info', label: '套餐与流量' },
  { key: 'protocols', label: '出口协议' },
  { key: 'relay', label: '中转' },
  { key: 'jobs', label: '最近任务' },
])
</script>

<template>
  <a-drawer
    v-model:open="open"
    :title="s?.name ?? ''"
    :size="mobile ? '100%' : 640"
    :placement="mobile ? 'bottom' : 'right'"
    destroy-on-hidden
  >
    <template v-if="s">
      <a-alert v-if="s.pendingDeploy && s.deployedAt" type="warning" show-icon class="mb-3" title="有改动未部署">
        <template #action>
          <a-button size="small" type="primary" :disabled="!!s.activeJobId" @click="emit('deploy')">
            立即部署
          </a-button>
        </template>
      </a-alert>
      <a-alert v-if="error" type="error" show-icon class="mb-3" :title="error.error" :description="serverErrorHelp(error.code) || undefined" closable @close="error = null" />
      <a-tabs v-model:active-key="active" :items="tabItems" />

      <!-- 概况 -->
      <div v-if="active === 'overview'" class="grid gap-4">
        <a-descriptions :column="1" size="small" bordered>
          <a-descriptions-item label="状态">
            {{ relayStatusMeta(s.status).label }}<span v-if="s.statusMessage" class="text-sy-warn">（{{ s.statusMessage }}）</span>
          </a-descriptions-item>
          <a-descriptions-item label="地址">
            <span class="mono">{{ serverDisplayAddress(s) }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="SSH">
            <span class="mono">{{ s.sshUser }}@{{ s.host }}:{{ s.sshPort }}</span>
            <span class="text-sy-faint">{{ s.hasCredentials ? '（已保存凭据）' : '（未保存凭据）' }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="指纹">
            <span class="mono sy-break text-caption">{{ formatFingerprint(s.hostKeyFingerprint) }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="系统">
            {{ [s.os, s.arch].filter(Boolean).join(' · ') || '—' }}<span v-if="s.singBoxVersion" class="mono">，sing-box {{ s.singBoxVersion }}</span>
          </a-descriptions-item>
          <a-descriptions-item label="部署时间">
            {{ s.deployedAt ? formatTime(s.deployedAt) : '未部署' }}
          </a-descriptions-item>
        </a-descriptions>
        <a-alert v-if="s.securityGroupPorts" type="info" show-icon :title="securityGroupAlert(s.securityGroupPorts)" />
        <div class="grid gap-3">
          <div class="sy-row justify-between gap-3">
            <div class="min-w-0">
              <div class="text-body font-500">
                自动放行服务器防火墙端口
              </div>
              <div class="text-caption text-sy-muted">
                ufw / firewalld；下次部署时生效
              </div>
            </div>
            <a-switch :checked="s.firewallAuto ?? true" :loading="busy === 'fw'" aria-label="自动放行服务器防火墙端口" @change="(v: any) => patch('fw', { firewallAuto: !!v })" />
          </div>
          <div v-if="exit" class="sy-row justify-between gap-3">
            <div class="min-w-0">
              <div class="text-body font-500">
                允许访问服务器所在的内网
              </div>
              <div class="text-caption text-sy-muted">
                一般不需要；关闭更安全。下次部署时生效
              </div>
            </div>
            <a-switch :checked="!!s.exitAllowPrivate" :loading="busy === 'priv'" aria-label="允许访问服务器所在的内网" @change="(v: any) => patch('priv', { exitAllowPrivate: !!v })" />
          </div>
          <div v-if="exit" class="grid gap-2">
            <div class="min-w-0">
              <div class="text-body font-500">
                出口 DNS
              </div>
              <div class="text-caption text-sy-muted">
                这台服务器访问网站时用哪个 DNS 解析域名。现在：{{ exitDnsLabel(s.exitDns) }}。下次部署时生效
              </div>
            </div>
            <ExitDnsField ref="dnsField" v-model="dnsDraft" :disabled="busy === 'dns'" />
            <div v-if="dnsDirty" class="sy-row gap-2">
              <a-button type="primary" size="small" :loading="busy === 'dns'" :disabled="!!dnsField?.problem" @click="saveDns">
                保存
              </a-button>
              <a-button size="small" :disabled="busy === 'dns'" @click="dnsDraft = s.exitDns ?? ''">
                撤销修改
              </a-button>
            </div>
          </div>
        </div>
      </div>

      <!-- 套餐与流量 (v0.11 购买与到期 + v0.16 流量额度) -->
      <div v-else-if="active === 'info'" class="grid gap-4">
        <div class="text-caption text-sy-muted">
          只给你自己看的记录，改了不需要重新部署。
        </div>
        <ServerInfoForm v-model:info="infoDraft" :compact="mobile" />
        <div class="sy-row gap-2">
          <a-button type="primary" :loading="busy === 'info'" :disabled="!infoDirty" @click="saveInfo">
            保存
          </a-button>
          <a-button v-if="infoDirty" @click="resetInfo">
            撤销修改
          </a-button>
          <span v-if="infoSaved && !infoDirty" class="text-caption text-sy-ok">已保存</span>
          <a v-if="s.info?.renewUrl" :href="s.info.renewUrl" target="_blank" rel="noopener noreferrer" class="text-body-sm ml-auto">去续费 ↗</a>
        </div>

        <a-divider class="my-1!" />
        <div class="grid gap-3">
          <div>
            <div class="text-body font-500">
              流量额度
            </div>
            <div class="text-caption text-sy-muted">
              VPS 每月限流量时填上，快用完会提醒你。改了立即生效，不需要重新部署。
            </div>
          </div>
          <a-alert v-if="quotaLoadFailed" type="warning" show-icon title="读取流量额度失败" />
          <a-alert v-else-if="extras && !extras.statsEnabled" type="info" show-icon title="这台服务器没开「用量统计」" description="开启后（在 流量与用量 › 服务器 里）才统计它的流量；额度可以先填好。" />
          <TrafficQuotaForm v-model="quotaDraft" :compact="mobile" />
          <div class="sy-row gap-2">
            <a-button type="primary" :loading="busy === 'quota'" :disabled="!quotaDirty || !!quotaProblem || quotaLoadFailed" @click="saveQuota">
              保存流量额度
            </a-button>
            <span v-if="quotaSaved && !quotaDirty" class="text-caption text-sy-ok">已保存</span>
            <RouterLink :to="{ name: 'usage', query: { tab: 'servers' } }" class="text-body-sm ml-auto">
              查看本期流量 ›
            </RouterLink>
          </div>
        </div>
      </div>

      <!-- 出口协议 -->
      <div v-else-if="active === 'protocols'" class="grid gap-4">
        <template v-if="exit">
          <GeneratedNodesList :server="s" @share="(id, name) => emit('share', id, name)" />
          <div class="grid gap-1.5">
            <div class="text-body font-500">
              经过哪台中转
            </div>
            <div class="text-caption text-sy-muted">
              选了中转机后，生成的节点会先连到中转机，再由它连到这台服务器。立即生效，不需要重新部署。
            </div>
            <a-select
              :value="s.viaRelayId ?? 0"
              class="w-full"
              :loading="busy === 'via'"
              :options="[{ value: 0, label: '不经过中转（直接连接）' }, ...viaChoices]"
              @update:value="(v: any) => patch('via', { viaRelayId: v ? Number(v) : null })"
            />
          </div>
        </template>
        <div v-else class="text-body-sm text-sy-muted">
          这台服务器还没有出口协议，只做中转。添加协议后它就能直接当出口用。
        </div>
        <div>
          <a-button type="primary" :disabled="!!s.activeJobId" @click="emit('protocols')">
            {{ exit ? '修改协议' : '添加出口协议' }}
          </a-button>
        </div>
      </div>

      <!-- 中转 -->
      <div v-else-if="active === 'relay'" class="grid gap-4">
        <div class="sy-row justify-between gap-3">
          <div class="min-w-0">
            <div class="text-body font-500">
              中转功能
            </div>
            <div class="text-caption text-sy-muted">
              开启后可以让你的其它节点经由这台服务器连接（SS2022，占用一个端口）。改动后需要重新部署。
            </div>
          </div>
          <a-switch
            :checked="relayRole"
            :disabled="!exit"
            :loading="busy === 'role'"
            aria-label="中转功能"
            @change="(v: any) => patch('role', { roleRelay: !!v })"
          />
        </div>
        <template v-if="relayRole">
          <div class="text-body-sm">
            中转地址：<span class="mono">{{ s.listenPort ? relayDisplayAddress(s) : '部署后分配端口' }}</span>
          </div>
          <div class="sy-row text-body-sm text-sy-muted">
            经中转延迟 <LatencyBadge :ms="s.deployedAt ? s.lastDelayMs : null" />
          </div>
          <div class="text-body-sm">
            {{ chained.length ? `${chained.length} 个节点经由它：${chained.slice(0, 5).map(n => n.name).join('、')}${chained.length > 5 ? '…' : ''}` : '还没有节点经由它' }}
          </div>
          <div>
            <a-button @click="emit('nodes')">
              选择经由它的节点
            </a-button>
          </div>
        </template>
      </div>

      <!-- 最近任务 -->
      <div v-else class="grid gap-3">
        <template v-if="s.activeJobId">
          <div class="text-body-sm text-sy-muted">
            {{ job?.kind === 'uninstall' ? '正在卸载' : '正在部署' }}
          </div>
          <DeployProgress :job="job" @cancel="cancel" />
        </template>
        <div v-else class="text-body-sm text-sy-muted grid gap-1">
          <span>现在没有进行中的任务。</span>
          <span v-if="s.deployedAt">上次部署：{{ formatTime(s.deployedAt) }}</span>
          <span v-if="s.lastCheckAt">上次检测：{{ formatTime(s.lastCheckAt) }}</span>
          <span v-if="s.statusMessage" class="text-sy-warn">{{ s.statusMessage }}</span>
        </div>
      </div>
    </template>
  </a-drawer>
</template>
