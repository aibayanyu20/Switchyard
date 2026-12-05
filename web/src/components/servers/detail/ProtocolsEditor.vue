<script setup lang="ts">
import type { InboundInput, Relay } from '@/api/types'
import type { RealityCheckFn } from '../types'
import { DeleteOutlined, DownOutlined, RightOutlined, UndoOutlined } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { ApiError, serversApi } from '@/api'
import { useServerCatalog } from '@/composables/useServerCatalog'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { assignNatPorts, isNat, natPortProblems } from '@/utils/natPorts'
import { hasPortRange } from '@/utils/portRange'
import { followOutside, protocolsSnapshot, protocolsUpdateBody } from '@/utils/serverDetail'
import { catalogIdOf, cloneSpec, hasRelayRole, portProblems, serverErrorHelp, specProblems, toInboundInput } from '@/utils/servers'
import PortFirewallStep from '../PortFirewallStep.vue'
import ProtocolCard from '../ProtocolCard.vue'
import ProtocolPicker from '../ProtocolPicker.vue'

/**
 * v0.18 修改协议, inline on the server page (was EditProtocolsModal on top of the detail drawer):
 * edit / remove existing protocols (their nodes keep their id), add new ones, ports and firewall.
 * 只保存 updates the record (「有改动未部署」); 保存并部署 asks the page to start the deploy.
 */
const props = defineProps<{ server: Relay }>()
const emit = defineEmits<{ cancel: [], saved: [server: Relay, deploy: boolean] }>()

const cat = useServerCatalog()
const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()

interface Row { spec: InboundInput, label: string, nodeName: string, removed: boolean, expanded: boolean }
const rows = ref<Row[]>([])
const added = ref<Record<string, InboundInput>>({})
const firewallAuto = ref(true)
const exitAllowPrivate = ref(false)
const saving = ref(false)
const error = ref<{ code: string, error: string, refs: string[], problems: string[] } | null>(null)
const baseline = ref('')
/** the specs as saved on the server (baseline for 「有修改」) */
const baseSpecs = ref<InboundInput[]>([])

const kept = computed(() => rows.value.filter(r => !r.removed).map(r => r.spec))
const finalSpecs = computed(() => [...kept.value, ...Object.values(added.value)])
const dirty = computed(() => protocolsSnapshot(finalSpecs.value, firewallAuto.value, exitAllowPrivate.value) !== baseline.value)

// reset on another server only: the relays store re-polls with fresh objects every 15 s
watch(() => props.server.id, () => {
  void cat.load()
  const s = props.server
  rows.value = (s.inbounds ?? []).map(ib => ({
    spec: cloneSpec(toInboundInput(ib)),
    label: ib.label,
    nodeName: ib.nodeName,
    removed: false,
    expanded: false,
  }))
  added.value = {}
  firewallAuto.value = s.firewallAuto ?? true
  exitAllowPrivate.value = s.exitAllowPrivate ?? false
  error.value = null
  baseSpecs.value = finalSpecs.value.map(cloneSpec)
  baseline.value = protocolsSnapshot(baseSpecs.value, firewallAuto.value, exitAllowPrivate.value)
}, { immediate: true })

// the page's 设置 card patches the same two switches right away: follow it unless the user changed them here
watch(() => [props.server.firewallAuto ?? true, props.server.exitAllowPrivate ?? false] as const, ([fw, priv], [oldFw, oldPriv]) => {
  firewallAuto.value = followOutside(firewallAuto.value, oldFw, fw)
  exitAllowPrivate.value = followOutside(exitAllowPrivate.value, oldPriv, priv)
  baseline.value = protocolsSnapshot(baseSpecs.value, fw, priv)
})

const relayRole = computed(() => hasRelayRole(props.server) && props.server.roleRelay !== false)
const labels = computed(() => [...rows.value.filter(r => !r.removed).map(r => r.label), ...Object.keys(added.value).map(id => cat.byId(id)?.short ?? id)])
const natCtx = computed(() => ({ ports: props.server.natPorts ?? [], sshPort: props.server.sshPort, roleRelay: relayRole.value, relayPort: props.server.listenPort }))
// NAT machine: an added protocol takes a forwarded port right away (shown in the port table below)
watch(() => (isNat(props.server) ? JSON.stringify([natCtx.value, finalSpecs.value.map(s => [s.protocol, s.port, s.security, s.tlsMode])]) : ''), (k) => {
  if (!k)
    return
  const a = assignNatPorts(finalSpecs.value, natCtx.value)
  finalSpecs.value.forEach((s, i) => {
    if ((s.port ?? 0) !== a.ports[i]) {
      s.port = a.ports[i]!
      s.portAuto = !s.port
    }
  })
}, { immediate: true })
// 放行的端口区间: a protocol added here gets its port from the range (自动) instead of the preset's 443
const rangeSeen = new Set<string>()
watch(() => Object.keys(added.value).join(','), () => {
  for (const id of [...rangeSeen]) {
    if (!(id in added.value))
      rangeSeen.delete(id)
  }
  for (const [id, sp] of Object.entries(added.value)) {
    if (rangeSeen.has(id))
      continue
    rangeSeen.add(id)
    const def = cat.byId(id)?.defaultPort
    if (hasPortRange(props.server) && def && sp.port === def && sp.tlsMode !== 'acme') {
      sp.port = 0
      sp.portAuto = true
    }
  }
})
const problems = computed(() => {
  const out = finalSpecs.value.flatMap(s => specProblems(s))
  out.push(...(isNat(props.server) ? natPortProblems(finalSpecs.value, labels.value, natCtx.value) : portProblems(finalSpecs.value.map((s, i) => ({ port: s.port ?? 0, protocol: s.protocol ?? '', name: labels.value[i] })), {
    sshPort: props.server.sshPort,
    relayPort: relayRole.value ? props.server.listenPort : null,
  })).filter(Boolean))
  if (!finalSpecs.value.length && !relayRole.value)
    out.push('至少保留一个协议（或在「中转」里开启中转功能）')
  return out
})

const checkReality: RealityCheckFn = async (host) => {
  try {
    const res = await serversApi.realityCheck(props.server.id, [host])
    const r = res.results.find(x => x.host === host) ?? res.results[0]
    if (!r)
      return { ok: false, ms: 0, detail: res.error ?? '' }
    return { ok: r.ok, ms: r.ms, detail: r.error }
  }
  catch (e) {
    if (e instanceof ApiError && e.code === 'credentials_required')
      return { ok: false, ms: 0, detail: '没有保存 SSH 凭据，无法检测；部署时会再检查一次' }
    return { ok: false, ms: 0, detail: e instanceof Error ? e.message : String(e) }
  }
}

async function save(deploy: boolean) {
  if (problems.value.length)
    return
  saving.value = true
  error.value = null
  try {
    const res = await serversApi.update(props.server.id, protocolsUpdateBody(finalSpecs.value, firewallAuto.value, exitAllowPrivate.value, props.server))
    relaysStore.upsert(res.server)
    void nodesStore.load()
    baseSpecs.value = finalSpecs.value.map(cloneSpec)
    baseline.value = protocolsSnapshot(baseSpecs.value, firewallAuto.value, exitAllowPrivate.value)
    emit('saved', res.server, deploy)
  }
  catch (e) {
    const err = e instanceof ApiError ? e : null
    const msg = e instanceof Error ? e.message : String(e)
    // the message usually lists the refs already
    const refs = (Array.isArray(err?.body.refs) ? (err!.body.refs as unknown[]).map(String) : []).filter(r => !msg.includes(r))
    error.value = { code: err?.code ?? '', error: msg, refs, problems: err?.problems ?? [] }
  }
  finally {
    saving.value = false
  }
}

defineExpose({ dirty })
</script>

<template>
  <div class="grid gap-5">
    <section class="grid gap-2">
      <div class="text-body font-500">
        已有协议
      </div>
      <div v-if="!rows.length" class="text-body-sm text-sy-muted">
        还没有出口协议。在下面添加后，这台服务器就能直接当出口用。
      </div>
      <div v-for="(r, i) in rows" :key="r.spec.key ?? i" class="sy-ep" :class="{ 'sy-ep--removed': r.removed }">
        <div class="sy-row min-w-0">
          <button type="button" class="sy-ep-toggle" :disabled="r.removed" :aria-expanded="r.expanded" @click="r.expanded = !r.expanded">
            <DownOutlined v-if="r.expanded" />
            <RightOutlined v-else />
            <span class="font-500 truncate">{{ r.label }}</span>
            <span class="text-caption text-sy-muted mono">{{ r.spec.port || '自动' }}</span>
          </button>
          <span class="text-caption text-sy-faint truncate flex-1">{{ r.nodeName ? `节点：${r.nodeName}` : '' }}</span>
          <a-button v-if="!r.removed" size="small" type="text" danger :aria-label="`移除 ${r.label}`" @click="r.removed = true; r.expanded = false">
            <template #icon>
              <DeleteOutlined />
            </template>
          </a-button>
          <a-button v-else size="small" type="text" @click="r.removed = false">
            <template #icon>
              <UndoOutlined />
            </template>
            撤销
          </a-button>
        </div>
        <div v-if="r.removed" class="text-caption text-sy-bad mt-1">
          将移除：它生成的节点会被删除（正被设备或规则使用时无法移除）
        </div>
        <div v-if="r.expanded && !r.removed && cat.byId(catalogIdOf(r.spec as any))" class="mt-2">
          <ProtocolCard
            :entry="cat.byId(catalogIdOf(r.spec as any))!"
            selected
            locked
            :spec="r.spec"
            :check-reality="checkReality"
            hide-port
          />
        </div>
      </div>
    </section>

    <section class="grid gap-2">
      <div class="text-body font-500">
        添加协议
      </div>
      <a-skeleton v-if="!cat.catalog.value" active :paragraph="{ rows: 3 }" />
      <ProtocolPicker
        v-else
        v-model="added"
        :entries="cat.entries.value"
        :unsupported="cat.catalog.value.unsupported"
        :check-reality="checkReality"
        hide-port
      />
    </section>

    <section v-if="finalSpecs.length" class="grid gap-2">
      <div class="text-body font-500">
        端口与防火墙
      </div>
      <PortFirewallStep
        v-model:firewall-auto="firewallAuto"
        v-model:exit-allow-private="exitAllowPrivate"
        :specs="finalSpecs"
        :labels="labels"
        :ssh-port="server.sshPort"
        :relay-port="server.listenPort"
        :role-relay="relayRole"
        firewall="unknown"
        :can-recheck="false"
        :nat-ports="server.natPorts ?? []"
      />
    </section>

    <a-alert v-if="error" type="error" show-icon :title="error.error">
      <template v-if="error.refs.length || error.problems.length || serverErrorHelp(error.code)" #description>
        <div class="text-body-sm grid gap-1">
          <span v-if="serverErrorHelp(error.code)">{{ serverErrorHelp(error.code) }}</span>
          <ul v-if="error.refs.length || error.problems.length" class="m-0 pl-4">
            <li v-for="x in [...error.refs, ...error.problems]" :key="x">
              {{ x }}
            </li>
          </ul>
        </div>
      </template>
    </a-alert>

    <div class="sy-ep-foot">
      <span v-if="problems.length" class="text-body-sm text-sy-bad mr-auto min-w-0 sy-break">{{ problems[0] }}</span>
      <a-button :disabled="saving" @click="emit('cancel')">
        取消
      </a-button>
      <a-button :loading="saving" :disabled="!!problems.length" @click="save(false)">
        只保存
      </a-button>
      <a-button type="primary" :loading="saving" :disabled="!!problems.length || !!server.activeJobId" @click="save(true)">
        保存并部署
      </a-button>
    </div>
  </div>
</template>

<style scoped>
.sy-ep {
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  min-width: 0;
}
.sy-ep--removed {
  background: var(--sy-sunken);
  opacity: .8;
}
.sy-ep--removed .sy-ep-toggle span { text-decoration: line-through; }
.sy-ep-toggle {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: var(--sy-fg);
  cursor: pointer;
}
.sy-ep-toggle:disabled { cursor: default; }
.sy-ep-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--sy-line);
}
</style>
