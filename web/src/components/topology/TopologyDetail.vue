<script setup lang="ts">
import type { DiscoveredClient, EffectiveRulesResponse, OutboundRef, TopoClient, TopologyResponse, TopoRouteLayer } from '@/api/types'
import { computed, ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import LatencyText from '@/components/common/LatencyText.vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useUiStore } from '@/stores/ui'
import { LAYER_META } from '@/utils/layers'
import { describeCondition } from '@/utils/rules'
import { chainedRelayOf, formatFlow, formatRate, modeLabel, outboundLabelOf, relayStatusLabel, TOPO_LAYERS, unknownState, viaLabel } from '@/utils/topology'

/** Side panel for the selected topology box. */
const props = defineProps<{ data: TopologyResponse, selected: string }>()
const emit = defineEmits<{ select: [id: string | null], refresh: [] }>()

const ruleSets = useRuleSetsStore()
void ruleSets.ensure()

const LAYER_DESC: Record<TopoRouteLayer, string> = {
  pre: '所有设备共用、最先检查的全局规则（比如拦截广告），设备自己的规则也盖不过它。设备可以关闭「继承全局规则」，或单独跳过某条。',
  device: '每台设备自己的规则，在前置全局规则之后检查，可以覆盖节点规则和后置的全局规则。',
  profile: '设备选用的规则方案，在设备自己的规则之后检查。同一个方案也可以给订阅用户用。',
  node: '设备默认出口那个节点的规则，跟着节点走。设备可以关闭「继承节点规则」。',
  global: '所有设备共用的规则（后置），比如局域网直连，在设备和节点规则之后检查。设备可以关闭「继承全局规则」，或单独跳过某条。',
  external: '设备默认出口那个节点所属外部订阅的规则，排在我们自己的规则之后。',
  default: '上面的规则都没命中时，走设备的默认出口。',
}

const client = computed<TopoClient | undefined>(() => props.data.clients.find(c => c.id === props.selected))
const outbound = computed(() => props.selected.startsWith('out:') ? props.data.outbounds.find(o => `out:${o.ref}` === props.selected) : undefined)
/** v0.7: relay column box (relay:<id>) */
const relay = computed(() => props.selected.startsWith('relay:') ? props.data.relays?.find(r => `relay:${r.id}` === props.selected) : undefined)
const relayNodes = computed(() => relay.value ? props.data.outbounds.filter(o => o.kind === 'node' && o.nodeId !== undefined && relay.value!.nodeIds.includes(o.nodeId)) : [])
/** the selected node outbound chains through a relay */
const outboundVia = computed(() => outbound.value ? chainedRelayOf(props.data, outbound.value.ref) : undefined)
const inbound = computed(() => props.selected.startsWith('in:') ? props.data.inbounds.find(i => `in:${i.id}` === props.selected) : undefined)
const layer = computed(() => {
  const l = props.selected.startsWith('layer:') ? props.selected.slice(6) : ''
  return (TOPO_LAYERS as readonly string[]).includes(l) ? l as TopoRouteLayer : null
})
const label = (ref: OutboundRef) => outboundLabelOf(props.data, ref)

// ---- device: effective rule chain (lazy, cached per device + routing signature) ----
const cache = new Map<string, EffectiveRulesResponse>()
const eff = shallowRef<EffectiveRulesResponse | null>(null)
const effLoading = ref(false)
watch(() => client.value?.kind === 'device' ? `${client.value.deviceId}|${JSON.stringify(client.value.routes)}` : null, async (key) => {
  eff.value = null
  const c = client.value
  if (!key || !c?.deviceId)
    return
  const hit = cache.get(key)
  if (hit) {
    eff.value = hit
    return
  }
  effLoading.value = true
  try {
    const res = await devicesApi.effectiveRules(c.deviceId)
    cache.set(key, res)
    if (client.value?.deviceId === c.deviceId)
      eff.value = res
  }
  catch {
    // keep the route summary only
  }
  finally {
    effLoading.value = false
  }
}, { immediate: true })
const effRows = computed(() => (eff.value?.rules ?? []).filter(r => r.rule.enabled))

// ---- discovered: one-click register (the app-wide wizard; the view refreshes on ui.lastCreatedDevice) ----
const ui = useUiStore()
const wizardClient = computed<DiscoveredClient | null>(() => {
  const c = client.value
  if (c?.kind !== 'discovered' || !c.sourceIp)
    return null
  return { ip: c.sourceIp, mac: c.mac ?? '', hostname: c.name !== c.sourceIp ? c.name : '', vendor: '', firstSeen: '', lastSeen: '', connections: c.totals.connections, upload: c.totals.upload, download: c.totals.download }
})

// ---- unknown policy ----
const unknownText = computed(() => {
  const c = client.value
  if (c?.kind !== 'unknown')
    return ''
  const def = c.routes.find(r => r.layer === 'default')
  if (c.routes.length === 1 && def?.outbound === 'block')
    return '拦截全部：没登记的设备不能通过旁路由上网'
  return `允许：先走前置全局规则，再走全局规则，其余走「${def ? label(def.outbound) : '直连'}」`
})

// ---- outbound: who uses / who is on it ----
const users = computed(() => {
  const o = outbound.value
  const groups: Array<{ layer: TopoRouteLayer, clients: TopoClient[] }> = []
  if (!o)
    return groups
  for (const l of TOPO_LAYERS) {
    const cs = props.data.clients.filter(c => c.routes.some(r => r.layer === l && r.outbound === o.ref))
    if (cs.length)
      groups.push({ layer: l, clients: cs })
  }
  return groups
})
const riders = computed(() => {
  const o = outbound.value
  if (!o)
    return []
  return props.data.clients.flatMap(c => c.live.filter(f => f.outbound === o.ref).map(f => ({ client: c, flow: f })))
})
const gatewayOn = computed(() => props.data.inbounds.some(i => i.id === 'gateway'))
const layerUsers = computed(() => layer.value ? props.data.clients.filter(c => c.routes.some(r => r.layer === layer.value)) : [])
</script>

<template>
  <div class="grid gap-3 text-body-sm min-w-0">
    <!-- client -->
    <template v-if="client">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-title font-600 break-all">{{ client.name }}</span>
        <span class="sy-chip" :class="client.mode === 'proxy' ? 'sy-chip-accent' : client.mode === 'gateway' ? 'sy-chip-signal' : 'sy-chip-plain'">{{ client.kind === 'device' ? modeLabel(client.mode) : '旁路由' }}</span>
        <span v-if="client.kind === 'device' && !client.enabled" class="sy-chip">已停用</span>
        <span v-else-if="client.kind === 'unknown'" class="color-ant-text-tertiary text-caption">{{ unknownState(client, data.live.available).text }}</span>
        <span v-else-if="client.online" class="lat-good text-caption">● 在线</span>
        <span v-else class="lat-none text-caption">● 离线</span>
      </div>
      <div v-if="client.sourceIp || client.mac" class="color-ant-text-secondary mono">
        <span v-if="client.sourceIp">IP {{ client.sourceIp }}</span>
        <span v-if="client.mac" class="ml-3">MAC {{ client.mac }}</span>
      </div>

      <template v-if="client.kind === 'device'">
        <div v-if="client.enabled && !client.inbounds.length" class="color-[var(--sy-warn)]">
          {{ gatewayOn ? '还没填这台设备的 IP 或 MAC，旁路由认不出它，暂时不能上网。' : '旁路由未开启，这台设备暂时不能上网。' }}
        </div>
        <div class="font-500 mt-1">
          规则怎么走（从上到下，先命中先生效）
        </div>
        <div v-if="!client.enabled" class="color-ant-text-tertiary">
          这台设备已停用，现在不能上网。
        </div>
        <a-skeleton v-else-if="effLoading && !eff" active :paragraph="{ rows: 2 }" />
        <ol v-else class="topo-rules">
          <template v-if="eff">
            <li v-for="(r, i) in effRows" :key="i">
              <span class="sy-chip shrink-0" :class="`sy-chip-${LAYER_META[r.layer].tone}`">{{ LAYER_META[r.layer].tag }}</span>
              <span class="min-w-0 break-all">{{ describeCondition(r.rule.match, ruleSets.label) }}</span>
              <span class="color-ant-text-tertiary">→</span>
              <OutboundTag :value="r.rule.outbound" />
            </li>
          </template>
          <template v-else>
            <li v-for="(r, i) in client.routes.filter(x => x.layer !== 'default')" :key="i">
              <span class="sy-chip shrink-0" :class="`sy-chip-${LAYER_META[r.layer].tone}`">{{ LAYER_META[r.layer].tag }}</span>
              <span>{{ r.rules }} 条规则</span>
              <span class="color-ant-text-tertiary">→</span>
              <OutboundTag :value="r.outbound" />
            </li>
          </template>
          <li v-for="r in client.routes.filter(x => x.layer === 'default')" :key="`d-${r.outbound}`">
            <span class="sy-chip sy-chip-plain shrink-0">默认</span>
            <span>其余全部</span>
            <span class="color-ant-text-tertiary">→</span>
            <OutboundTag :value="r.outbound" />
          </li>
        </ol>
      </template>

      <div v-if="client.kind === 'unknown'" class="grid gap-1">
        <div>{{ unknownText }}</div>
        <div class="color-ant-text-tertiary text-caption">
          这不是一台真实的设备，开着旁路由就会一直显示。没登记的局域网设备把网关指向本服务器后，按这个策略上网。
        </div>
      </div>

      <div class="font-500 mt-1">
        正在走<span class="color-ant-text-tertiary font-400 text-caption">（约，每 {{ data.live.intervalSec || 10 }} 秒更新）</span>
      </div>
      <div v-if="!data.live.available" class="color-ant-text-tertiary">
        实时数据不可用（sing-box 未运行？）
      </div>
      <div v-else-if="!client.live.length" class="color-ant-text-tertiary">
        现在没有连接
      </div>
      <table v-else class="topo-table">
        <thead>
          <tr>
            <th>出口</th><th>方式</th><th>连接</th><th>↓ / ↑</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="f in client.live" :key="`${f.outbound}|${f.via}`">
            <td><OutboundTag :value="f.outbound" /></td>
            <td>{{ viaLabel(f.via) }}</td>
            <td class="mono">
              {{ f.connections }}
            </td>
            <td class="mono whitespace-nowrap">
              {{ formatRate(f.downRate) }} / {{ formatRate(f.upRate) }}
            </td>
          </tr>
        </tbody>
      </table>

      <div class="flex flex-wrap gap-2 mt-1">
        <template v-if="client.kind === 'device'">
          <router-link :to="`/devices/${client.deviceId}#rules`">
            <a-button size="small" type="primary">
              编辑规则
            </a-button>
          </router-link>
          <router-link :to="`/devices/${client.deviceId}`">
            <a-button size="small">
              测试一下
            </a-button>
          </router-link>
        </template>
        <a-button v-else-if="client.kind === 'discovered'" size="small" type="primary" @click="ui.openAddDevice({ client: wizardClient })">
          登记为设备
        </a-button>
        <!-- 其他设备 (the unknown-device policy): set on the 旁路由 page's 接入设备 tab (v0.35) -->
        <router-link v-else to="/gateway?tab=devices">
          <a-button size="small">
            旁路由设置
          </a-button>
        </router-link>
      </div>
    </template>

    <!-- outbound -->
    <template v-else-if="outbound">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-title font-600 break-all">{{ outbound.label }}</span>
        <span v-if="outbound.missing" class="sy-chip sy-chip-bad">已删除</span>
        <span v-else-if="!outbound.enabled" class="sy-chip">已停用</span>
      </div>
      <div v-if="outbound.kind === 'node' && !outbound.missing" class="color-ant-text-secondary">
        {{ outbound.protocol }} · 延迟 <LatencyText :ms="outbound.latencyMs" />
      </div>
      <div v-else-if="outbound.kind === 'relay' && !outbound.missing" class="color-ant-text-secondary">
        从中转机直接出网（出口 IP 是中转机的 IP）· 延迟 <LatencyText :ms="outbound.latencyMs" />
      </div>
      <div v-else-if="outbound.kind !== 'node' && outbound.kind !== 'relay'" class="color-ant-text-secondary">
        {{ outbound.kind === 'direct' ? '不经过代理，直接从本服务器出去' : '直接断开，不让访问' }}
      </div>
      <div v-if="outboundVia" class="flex flex-wrap items-center gap-1.5 color-ant-text-secondary">
        经由中转机
        <a href="#" class="topo-link" @click.prevent="emit('select', `relay:${outboundVia.id}`)">{{ outboundVia.name }}</a>
        <span v-if="outboundVia.status !== 'ready'" class="sy-chip sy-chip-bad">{{ relayStatusLabel(outboundVia.status) }}：连接会失败，不会改走直连</span>
      </div>
      <div v-if="outbound.missing" class="color-[var(--sy-bad)]">
        这个{{ outbound.kind === 'relay' ? '中转机' : '节点' }}已经被删除，但还有规则指向它，请修改这些规则。
      </div>
      <div class="font-500 mt-1">
        谁在用（规则指向这里）
      </div>
      <div v-if="!users.length" class="color-ant-text-tertiary">
        没有规则指向这里
      </div>
      <div v-for="g in users" :key="g.layer" class="flex flex-wrap items-center gap-1.5">
        <span class="sy-chip" :class="`sy-chip-${LAYER_META[g.layer].tone}`">{{ LAYER_META[g.layer].name }}</span>
        <a v-for="c in g.clients" :key="c.id" href="#" class="topo-link" @click.prevent="emit('select', c.id)">{{ c.name }}</a>
      </div>
      <div class="font-500 mt-1">
        谁在走<span class="color-ant-text-tertiary font-400 text-caption">（约）</span>
      </div>
      <div v-if="!data.live.available" class="color-ant-text-tertiary">
        实时数据不可用（sing-box 未运行？）
      </div>
      <div v-else-if="!riders.length" class="color-ant-text-tertiary">
        现在没有连接
      </div>
      <div v-for="r in riders" :key="`${r.client.id}|${r.flow.via}`" class="flex flex-wrap gap-2 items-center">
        <a href="#" class="topo-link" @click.prevent="emit('select', r.client.id)">{{ r.client.name }}</a>
        <span class="color-ant-text-tertiary text-caption">{{ viaLabel(r.flow.via) }} · {{ formatFlow(r.flow) }}</span>
      </div>
      <div class="mt-1">
        <router-link :to="outbound.kind === 'relay' ? '/relays' : '/nodes'">
          <a-button size="small">
            {{ outbound.kind === 'relay' ? '去中转机页' : '去节点页' }}
          </a-button>
        </router-link>
      </div>
    </template>

    <!-- relay (v0.7) -->
    <template v-else-if="relay">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-title font-600 break-all">{{ relay.name }}</span>
        <span class="sy-chip" :class="relay.status === 'ready' ? 'sy-chip-ok' : relay.status === 'failed' ? 'sy-chip-bad' : 'sy-chip-warn'">{{ relayStatusLabel(relay.status) }}</span>
        <span v-if="!relay.enabled" class="sy-chip">已停用</span>
      </div>
      <div class="color-ant-text-secondary">
        中转机 <span class="mono">{{ relay.host }}</span> · 经中转延迟 <LatencyText :ms="relay.latencyMs" />
      </div>
      <div class="color-ant-text-secondary">
        流量先到这台中转机，再由它连到下面的节点{{ relay.asOutbound ? '；也有规则直接从它出网' : '' }}。
      </div>
      <div class="font-500 mt-1">
        经由它的节点
      </div>
      <div v-if="!relayNodes.length" class="color-ant-text-tertiary">
        暂时没有
      </div>
      <div class="flex flex-wrap gap-1.5">
        <a v-for="o in relayNodes" :key="o.ref" href="#" class="topo-link" @click.prevent="emit('select', `out:${o.ref}`)">{{ o.label }}</a>
      </div>
      <div v-if="data.live.available" class="color-ant-text-tertiary text-caption">
        当前 {{ formatFlow(relay.totals) }}
      </div>
      <div class="mt-1">
        <router-link to="/relays">
          <a-button size="small">
            去中转机页
          </a-button>
        </router-link>
      </div>
    </template>

    <!-- inbound -->
    <template v-else-if="inbound">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-title font-600">{{ inbound.label }}</span>
        <span class="sy-chip" :class="inbound.active ? 'sy-chip-ok' : 'sy-chip-bad'">{{ inbound.active ? (inbound.id === 'proxy' ? '运行中' : '已生效') : (inbound.id === 'proxy' ? '未运行' : '未生效') }}</span>
      </div>
      <div v-if="inbound.id === 'proxy'" class="color-ant-text-secondary">
        设备填代理地址和账号上网。监听 <span class="mono">{{ inbound.listen }}:{{ inbound.port }}</span>
      </div>
      <div v-else class="color-ant-text-secondary">
        设备把网关和 DNS 指向本服务器<span v-if="inbound.listen">（<span class="mono">{{ inbound.listen }}</span>）</span>，不用装任何东西。
      </div>
      <div v-if="inbound.error" class="color-[var(--sy-bad)] break-all">
        {{ inbound.error }}
      </div>
      <div v-if="inbound.id === 'gateway'">
        <router-link to="/gateway">
          <a-button size="small">
            旁路由设置
          </a-button>
        </router-link>
      </div>
    </template>

    <!-- layer -->
    <template v-else-if="layer">
      <div class="flex flex-wrap items-center gap-2">
        <span class="sy-chip" :class="`sy-chip-${LAYER_META[layer].tone}`">{{ LAYER_META[layer].name }}</span>
      </div>
      <div class="color-ant-text-secondary">
        {{ LAYER_DESC[layer] }}
      </div>
      <div class="font-500 mt-1">
        用到它的设备
      </div>
      <div v-if="!layerUsers.length" class="color-ant-text-tertiary">
        暂时没有
      </div>
      <div class="flex flex-wrap gap-1.5">
        <a v-for="c in layerUsers" :key="c.id" href="#" class="topo-link" @click.prevent="emit('select', c.id)">{{ c.name }}</a>
      </div>
      <div v-if="layer === 'profile'">
        <router-link :to="{ name: 'rules', query: { tab: 'profiles' } }">
          <a-button size="small">
            去规则方案
          </a-button>
        </router-link>
      </div>
      <div v-if="layer === 'global' || layer === 'pre'">
        <router-link to="/rules">
          <a-button size="small">
            去全局规则
          </a-button>
        </router-link>
      </div>
    </template>

    <div v-else class="color-ant-text-tertiary">
      找不到选中的内容，可能已被删除。
    </div>
  </div>
</template>

<style scoped>
.topo-rules {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 6px;
}
.topo-rules li { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; min-width: 0; }
.topo-table { width: 100%; border-collapse: collapse; font-size: 12.5px; }
.topo-table th { text-align: left; font-weight: 500; color: var(--sy-muted); padding: 4px 6px 4px 0; border-bottom: 1px solid var(--sy-line); }
.topo-table td { padding: 4px 6px 4px 0; border-bottom: 1px solid var(--sy-line); vertical-align: middle; }
.topo-link { color: var(--sy-accent); }
.topo-link:hover { text-decoration: underline; }
</style>
