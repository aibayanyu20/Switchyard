<script setup lang="ts">
import type { DiscoveredClient, OutboundRef } from '@/api/types'
import type { Basics, RouteChoice } from '@/components/onboarding/onboarding'
import type { ChoiceValue } from '@/components/ui/choice'
import type { ModeKey } from '@/utils/presets'
import { CheckOutlined, GlobalOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, nextTick, onMounted, ref, useTemplateRef, watch } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import IdentifierInput from '@/components/gateway/IdentifierInput.vue'
import { defaultNode, routeSentence } from '@/components/onboarding/onboarding'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'
import { useGatewayClients } from '@/composables/useGatewayClients'
import { useNow } from '@/composables/useNow'
import { useDevicesStore } from '@/stores/devices'
import { useNodesStore } from '@/stores/nodes'
import { useUiStore } from '@/stores/ui'
import { relativeTime } from '@/utils/cards'
import { discoveredName, parseMac, unclaimedClients } from '@/utils/gateway'
import { nodeRef } from '@/utils/outbound'
import { MODES, RULE_PACKS } from '@/utils/presets'

/** 添加设备 ②「基本设置」: name, (旁路由) which device, how it goes online, which node. */
const props = defineProps<{ gateway: boolean }>()
const basics = defineModel<Basics>('basics', { required: true })
const route = defineModel<RouteChoice>('route', { required: true })
const emit = defineEmits<{ submit: [] }>()

const ui = useUiStore()
const nodesStore = useNodesStore()
const { nodes, loaded } = storeToRefs(nodesStore)
const devicesStore = useDevicesStore()
void devicesStore.ensure()

// ---- name -------------------------------------------------------------------
const nameRef = useTemplateRef<{ focus: () => void }>('nameRef')
onMounted(() => nextTick(() => nameRef.value?.focus?.()))
const nameTouched = ref(false)
const nameError = computed(() => {
  const n = basics.value.name.trim()
  if (!n)
    return nameTouched.value ? '给这台设备起个名字，方便以后认出它' : ''
  return n.length > 64 ? '最多 64 个字符' : ''
})

// ---- 旁路由: pick the device ----------------------------------------------
const discovered = useGatewayClients(5000)
const now = useNow(15_000)
const candidates = computed(() => props.gateway ? unclaimedClients(discovered.clients.value, devicesStore.devices).slice(0, 8) : [])
const manual = ref(false)
const picked = (c: DiscoveredClient) => basics.value.sourceIps.includes(c.ip)
function pick(c: DiscoveredClient) {
  const mac = c.mac ? parseMac(c.mac) : null
  basics.value = {
    ...basics.value,
    sourceIps: [c.ip],
    sourceMacs: mac && 'value' in mac ? [mac.value] : [],
    name: basics.value.name.trim() ? basics.value.name : discoveredName(c),
  }
}
function setIds(v: { ips: string[], macs: string[] }) {
  basics.value = { ...basics.value, sourceIps: v.ips, sourceMacs: v.macs }
}
const showManual = computed(() => manual.value || !candidates.value.length || (basics.value.sourceIps.length > 0 && !candidates.value.some(picked)))

// ---- 怎么上网 ---------------------------------------------------------------
const MODE_DESC: Record<ModeKey, string> = {
  'smart': '最常用，国内网站不绕路',
  'proxy-all': '除了局域网，所有流量都走节点',
  'only-sites': '默认直连，只有勾选的服务走代理',
  'direct-all': '不走代理，只用来管理',
}
const moreModes = ref(route.value.mode === 'direct-all')
const shownModes = computed(() => MODES.filter(m => m.key !== 'direct-all' || moreModes.value))
const mode = computed(() => MODES.find(m => m.key === route.value.mode) ?? MODES[0]!)
const proxyPacks = RULE_PACKS.filter(p => p.target === 'proxy')

function setRoute<K extends keyof RouteChoice>(k: K, v: RouteChoice[K]) {
  route.value = { ...route.value, [k]: v }
}
function onMode(v: ChoiceValue) {
  setRoute('mode', v as ModeKey)
}
function togglePack(key: string) {
  const has = route.value.packs.includes(key)
  setRoute('packs', has ? route.value.packs.filter(k => k !== key) : [...route.value.packs, key])
}

// ---- 走哪个节点 --------------------------------------------------------------
const usable = computed(() => nodes.value.filter(n => n.enabled))
onMounted(() => void nodesStore.ensure())
// preselect the fastest healthy node; drop a selection whose node disappeared
watch([usable, loaded], () => {
  const cur = route.value.node
  if (cur && (usable.value.some(n => nodeRef(n.id) === cur) || cur.startsWith('relay:')))
    return
  const d = defaultNode(nodes.value)
  setRoute('node', d ? nodeRef(d.id) : undefined)
}, { immediate: true })

const exitLabel = computed(() => route.value.node ? nodesStore.label(route.value.node) : '')
const preview = computed(() => {
  const name = basics.value.name.trim() || '这台设备'
  return `${name} → ${routeSentence(route.value.mode, exitLabel.value, route.value.packs, 'long')}`
})

function submit() {
  nameTouched.value = true
  emit('submit')
}
defineExpose({ touch: () => { nameTouched.value = true } })
</script>

<template>
  <form class="sy-wb" @submit.prevent="submit">
    <!-- 名称 -->
    <div class="sy-wb-field">
      <label for="sy-wb-name" class="sy-wb-label">名称</label>
      <a-input
        id="sy-wb-name"
        ref="nameRef"
        v-model:value="basics.name"
        size="large"
        placeholder="比如：客厅电视、工作电脑"
        :maxlength="64"
        :status="nameError ? 'error' : undefined"
        @blur="nameTouched = true"
        @press-enter="submit"
      />
      <div v-if="nameError" class="text-caption sy-wb-err">
        {{ nameError }}
      </div>
    </div>

    <!-- 旁路由: which device -->
    <div v-if="gateway" class="sy-wb-field">
      <div class="sy-wb-label">
        选择设备
      </div>
      <div v-if="candidates.length" class="sy-wb-clients" role="listbox" aria-label="发现的设备">
        <button
          v-for="c in candidates"
          :key="c.ip"
          type="button"
          role="option"
          class="sy-wb-client"
          :class="{ 'sy-wb-client--on': picked(c) }"
          :aria-selected="picked(c)"
          @click="pick(c)"
        >
          <span class="min-w-0 flex-1">
            <span class="mono font-500">{{ c.ip }}</span>
            <span v-if="c.hostname" class="text-body-sm sy-wb-host">{{ c.hostname }}</span>
            <span class="text-caption sy-wb-seen">{{ c.connections ? `当前 ${c.connections} 个连接` : `${relativeTime(c.lastSeen, now) || '刚刚'}活跃` }}</span>
          </span>
          <CheckOutlined v-if="picked(c)" class="sy-wb-check" />
        </button>
      </div>
      <div v-else class="text-caption sy-wb-hint">
        还没发现新设备。把设备的网关改成本服务器后它会自动出现，也可以直接填 IP。
      </div>
      <a-button v-if="candidates.length && !showManual" type="link" size="small" class="sy-wb-link" @click="manual = true">
        手动填写 IP 或 MAC
      </a-button>
      <div v-if="showManual" class="mt-2">
        <div v-if="candidates.length" class="text-caption sy-wb-hint mb-1">
          手动填写 IP 或 MAC
        </div>
        <IdentifierInput :ips="basics.sourceIps" :macs="basics.sourceMacs" required @change="setIds" />
      </div>
    </div>

    <!-- 怎么上网 -->
    <div class="sy-wb-field">
      <div class="sy-wb-label">
        怎么上网
      </div>
      <ChoiceCardGroup :model-value="route.mode" aria-label="怎么上网" :columns="2" @change="onMode">
        <ChoiceCard
          v-for="m in shownModes"
          :key="m.key"
          :value="m.key"
          :title="m.label"
          :badge="m.recommended ? '推荐' : undefined"
          :description="MODE_DESC[m.key]"
        />
      </ChoiceCardGroup>
      <a-button v-if="!moreModes" type="link" size="small" class="sy-wb-link" @click="moreModes = true">
        更多方式
      </a-button>
      <div v-if="mode.pickPacks" class="sy-wb-packs">
        <span class="text-body-sm sy-wb-hint">哪些服务走代理：</span>
        <button
          v-for="p in proxyPacks"
          :key="p.key"
          type="button"
          class="sy-chip sy-wb-pack"
          :class="{ 'sy-wb-pack--on': route.packs.includes(p.key) }"
          :aria-pressed="route.packs.includes(p.key)"
          :title="p.desc"
          @click="togglePack(p.key)"
        >
          <CheckOutlined v-if="route.packs.includes(p.key)" />{{ p.label }}
        </button>
      </div>
    </div>

    <!-- 走哪个节点 -->
    <div v-if="mode.needsNode" class="sy-wb-field">
      <div class="sy-wb-label">
        走哪个节点
      </div>
      <OutboundSelect
        v-if="usable.length"
        :value="route.node"
        nodes-only
        class="w-full"
        size="large"
        @update:value="(v: OutboundRef | undefined) => setRoute('node', v)"
      />
      <div v-else-if="loaded" class="sy-wb-nonode">
        <GlobalOutlined class="sy-wb-nonode-icon" aria-hidden="true" />
        <div class="min-w-0 flex-1">
          <div class="font-500">
            还没有节点
          </div>
          <div class="text-caption sy-wb-hint">
            节点就是代理线路。导入后会自动选上最快的那个。
          </div>
        </div>
        <a-button type="primary" @click="ui.openAddNode('paste')">
          现在添加
        </a-button>
      </div>
      <a-skeleton-input v-else active block />
    </div>

    <div v-if="route.mode !== 'direct-all'" class="sy-wb-switch">
      <a-switch :checked="route.blockAds" aria-label="顺便拦截广告" @update:checked="(v: unknown) => setRoute('blockAds', !!v)" />
      <span>顺便拦截广告</span>
    </div>

    <AdvancedSection storage-key="add-device" title="高级">
      <div class="sy-stack">
        <div class="sy-wb-field">
          <label for="sy-wb-note" class="sy-wb-label">备注</label>
          <a-input id="sy-wb-note" v-model:value="basics.note" placeholder="可选" />
        </div>
        <div v-if="!gateway" class="sy-wb-grid">
          <div class="sy-wb-field">
            <label for="sy-wb-user" class="sy-wb-label">用户名</label>
            <a-input id="sy-wb-user" v-model:value="basics.username" class="mono" placeholder="自动生成" autocomplete="off" />
          </div>
          <div class="sy-wb-field">
            <label for="sy-wb-pass" class="sy-wb-label">密码</label>
            <a-input id="sy-wb-pass" v-model:value="basics.password" class="mono" placeholder="自动生成" autocomplete="off" />
          </div>
        </div>
        <div v-if="!gateway" class="text-caption sy-wb-hint">
          不填会自动生成，之后在设备详情里随时能看到和复制。
        </div>
      </div>
    </AdvancedSection>

    <p class="text-body-sm sy-wb-preview" aria-live="polite">
      {{ preview }}
    </p>
  </form>
</template>

<style scoped>
.sy-wb {
  display: flex;
  flex-direction: column;
  gap: 20px;
}
.sy-wb-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.sy-wb-label {
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-wb-err {
  color: var(--sy-bad);
}
.sy-wb-hint {
  color: var(--sy-faint);
}
.sy-wb-link {
  align-self: flex-start;
  height: auto;
  padding: 0;
}
.sy-wb-clients {
  display: grid;
  gap: 8px;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 220px), 1fr));
}
.sy-wb-client {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 10px 12px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  text-align: start;
  cursor: pointer;
  transition: border-color .15s ease-out, background-color .15s ease-out;
}
.sy-wb-client > span {
  display: flex;
  flex-direction: column;
}
.sy-wb-client:hover {
  border-color: var(--sy-accent);
}
.sy-wb-client--on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
.sy-wb-host {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-wb-seen {
  color: var(--sy-faint);
}
.sy-wb-check {
  color: var(--sy-accent);
}
.sy-wb-packs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-top: 4px;
}
.sy-wb-pack {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font: inherit;
  cursor: pointer;
}
.sy-wb-pack--on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-wb-nonode {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 12px;
  padding: 12px 16px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-wb-nonode-icon {
  font-size: 20px;
  color: var(--sy-faint);
}
.sy-wb-switch {
  display: flex;
  align-items: center;
  gap: 10px;
}
.sy-wb-grid {
  display: grid;
  gap: 16px;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
}
.sy-wb-preview {
  margin: 0;
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-muted);
  overflow-wrap: anywhere;
}
</style>
