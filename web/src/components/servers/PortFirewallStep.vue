<script setup lang="ts">
import type { InboundInput, ServerPortState } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { firewallLabel } from '@/utils/relay'
import { formatPorts, inboundLabel, l4Text, portBusyText, portCheckSummary, portProblems, securityGroupAlert, serverPortSet } from '@/utils/servers'

/**
 * 端口与防火墙: one row per protocol (端口 editable, TCP/UDP shown), live per-L4 conflicts and
 * busy-port warnings from the last probe, the ufw/firewalld toggle and the always-shown
 * security-group reminder.
 */
const props = withDefaults(defineProps<{
  specs: InboundInput[]
  /** display name per spec (defaults to the protocol label) */
  labels?: string[]
  sshPort?: number
  /** relay port when the relay role is on (0/null = random) */
  relayPort?: number | null
  roleRelay?: boolean
  firewall?: string
  portStates?: ServerPortState[]
  rechecking?: boolean
  /** ports held by Switchyard's own service count as free (false for a new server record) */
  oursFree?: boolean
  /** show 「检查端口是否被占用」 (the parent handles @recheck by probing the server) */
  canRecheck?: boolean
}>(), { labels: () => [], sshPort: 22, relayPort: null, roleRelay: false, firewall: '', portStates: () => [], rechecking: false, oursFree: true, canRecheck: true })
const firewallAuto = defineModel<boolean>('firewallAuto', { default: true })
const exitAllowPrivate = defineModel<boolean>('exitAllowPrivate', { default: false })
const emit = defineEmits<{ recheck: [] }>()

const nameOf = (s: InboundInput, i: number) => props.labels[i] || inboundLabel({ protocol: s.protocol ?? 'vless', security: s.security, method: s.method, transport: s.transport })
const problems = computed(() => portProblems(props.specs.map((s, i) => ({ port: s.port ?? 0, protocol: s.protocol ?? '', name: nameOf(s, i) })), {
  sshPort: props.sshPort,
  relayPort: props.roleRelay ? props.relayPort : null,
}))
const sgText = computed(() => formatPorts(serverPortSet({
  roleRelay: props.roleRelay,
  listenPort: props.relayPort,
  inbounds: props.specs.map(s => ({ port: s.port ?? 0, protocol: s.protocol ?? 'vless' })),
})))
const hasAuto = computed(() => props.specs.some(s => !s.port) || (props.roleRelay && !props.relayPort))
const lowPort = computed(() => props.specs.some(s => s.port && s.port < 1024))
// 'unknown' = an existing server (not probed here): offer the toggle anyway
const hasFirewall = computed(() => props.firewall === 'ufw' || props.firewall === 'firewalld' || props.firewall === 'unknown')
const fwName = computed(() => (props.firewall === 'unknown' ? 'ufw/firewalld' : props.firewall))

const busyText = (s: InboundInput) => portBusyText(s.port ?? 0, s.protocol ?? '', props.portStates, { oursFree: props.oursFree })

// 「检查端口是否被占用」: show the result once the requested check finishes
const showSummary = ref(false)
function recheck() {
  showSummary.value = true
  emit('recheck')
}
const summary = computed(() => (showSummary.value && !props.rechecking ? portCheckSummary(props.portStates, { oursFree: props.oursFree }) : null))
// editing ports makes an old result stale
watch(() => props.specs.map(s => `${s.protocol}:${s.port}`).join(','), () => {
  showSummary.value = false
})

function setPort(s: InboundInput, v: number | null) {
  s.port = typeof v === 'number' && v > 0 ? v : 0
  s.portAuto = !s.port
}

defineExpose({ hasProblems: computed(() => problems.value.some(Boolean)) })
</script>

<template>
  <div class="grid gap-4">
    <div class="sy-pf" role="table" aria-label="协议端口">
      <div class="sy-pf-row sy-pf-headrow" role="row">
        <span role="columnheader">协议</span>
        <span role="columnheader">端口</span>
        <span role="columnheader">TCP/UDP</span>
      </div>
      <div v-for="(s, i) in specs" :key="i" class="sy-pf-row" role="row">
        <span role="cell" class="font-500 min-w-0 truncate">{{ nameOf(s, i) }}</span>
        <span role="cell" class="min-w-0">
          <a-input-number
            :value="s.port || null"
            :min="1"
            :max="65535"
            :precision="0"
            placeholder="自动"
            size="small"
            class="w-[120px]!"
            :status="problems[i] ? 'error' : undefined"
            :aria-label="`${labels[i] || s.protocol} 端口`"
            @update:value="(v: number | null) => setPort(s, v)"
          />
        </span>
        <span role="cell" class="mono text-body-sm text-sy-muted">{{ l4Text(s.protocol ?? '') }}</span>
        <div v-if="problems[i] || busyText(s)" class="sy-pf-msg" role="cell">
          <span v-if="problems[i]" class="text-sy-bad">{{ problems[i] }}</span>
          <span v-else class="text-sy-warn">{{ busyText(s) }}</span>
        </div>
      </div>
      <div v-if="roleRelay" class="sy-pf-row" role="row">
        <span role="cell" class="font-500">中转（SS2022）</span>
        <span role="cell" class="mono text-body-sm">{{ relayPort || '自动' }}</span>
        <span role="cell" class="mono text-body-sm text-sy-muted">TCP+UDP</span>
      </div>
    </div>
    <div class="flex flex-wrap items-center gap-2 text-caption text-sy-faint">
      <span v-if="hasAuto">「自动」的端口会在部署时随机选一个空闲端口（20000-60000），部署完成后显示在服务器详情里。</span>
      <span v-if="lowPort">443 端口更像正常网站，推荐。</span>
      <a-button v-if="canRecheck" size="small" type="link" class="px-0!" :loading="rechecking" @click="recheck">
        检查端口是否被占用
      </a-button>
      <span v-if="summary" role="status" :class="summary.ok ? 'text-sy-ok' : 'text-sy-warn'">{{ summary.text }}</span>
      <span v-else-if="showSummary && !rechecking && !portStates.length" role="status">只能检查已经填好的端口；「自动」端口部署时会自动选空闲的。</span>
    </div>

    <div v-if="hasFirewall" class="sy-pf-fw">
      <a-switch v-model:checked="firewallAuto" aria-label="自动放行端口" />
      <div class="min-w-0">
        <div class="text-body font-500">
          自动在服务器防火墙（{{ fwName }}）放行这些端口
        </div>
        <div class="text-caption text-sy-muted">
          <template v-if="firewall !== 'unknown'">检测到：{{ firewallLabel(firewall) }}。</template>关掉的话请自己放行：{{ sgText || '部署后显示的端口' }}
        </div>
      </div>
    </div>

    <a-alert type="warning" show-icon>
      <template #title>
        <span class="text-body-sm">{{ securityGroupAlert(sgText) }}</span>
      </template>
      <template v-if="hasAuto" #description>
        <span class="text-caption">自动选的端口部署完成后才知道，到时候会再提醒你。</span>
      </template>
    </a-alert>

    <a-checkbox v-model:checked="exitAllowPrivate">
      <span class="text-body-sm">允许通过这台服务器访问它所在的内网（一般不需要，默认禁止更安全）</span>
    </a-checkbox>
  </div>
</template>

<style scoped>
.sy-pf {
  display: grid;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-pf-row {
  display: grid;
  grid-template-columns: minmax(0, 1fr) 132px 72px;
  align-items: center;
  gap: 4px 12px;
  padding: 8px 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-pf-row:first-child { border-top: 0; }
.sy-pf-headrow {
  background: var(--sy-sunken);
  font-size: 12px;
  color: var(--sy-muted);
}
.sy-pf-msg {
  grid-column: 1 / -1;
  font-size: 12px;
}
.sy-pf-fw {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  padding: 12px 14px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
@media (max-width: 400px) {
  .sy-pf-row { grid-template-columns: minmax(0, 1fr) 124px 56px; gap: 4px 8px; padding: 8px; }
}
</style>
