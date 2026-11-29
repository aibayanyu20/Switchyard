<script setup lang="ts">
import type { Device, OutboundRef, Rule } from '@/api/types'
import type { RouteMode } from '@/components/onboarding/onboarding'
import type { ChoiceValue } from '@/components/ui/choice'
import type { ModeKey } from '@/utils/presets'
import { CheckOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { detectMode, MODE_LABELS, proxyPackKeys, routeExit, routeSentence, setRouteExit, switchMode } from '@/components/onboarding/onboarding'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { addPack, getPack, MODES, RULE_PACKS } from '@/utils/presets'

/**
 * 设备详情 → 上网方式: the preset (four ChoiceCards) and the one exit. Changes are emitted as a
 * whole {rules, defaultOutbound}; the page applies them instantly with an undo toast.
 */
const props = defineProps<{ device: Device, saving?: boolean }>()
const emit = defineEmits<{ apply: [next: { rules: Rule[], defaultOutbound: OutboundRef }, label: string] }>()

const nodesStore = useNodesStore()
const rules = computed(() => props.device.rules ?? [])
const mode = computed<RouteMode>(() => detectMode(rules.value, props.device.defaultOutbound))
const exit = computed(() => routeExit(rules.value, props.device.defaultOutbound))
const packs = computed(() => proxyPackKeys(rules.value))
const exitLabel = computed(() => exit.value ? nodesStore.label(exit.value) : '')
const sentence = computed(() => routeSentence(mode.value, exitLabel.value, packs.value))

const MODE_DESC: Record<ModeKey, string> = {
  'smart': '最常用，国内网站不绕路',
  'proxy-all': '除了局域网，所有流量都走节点',
  'only-sites': '默认直连，只有勾选的服务走代理',
  'direct-all': '不走代理，只用来管理',
}
const more = ref(false)
const shownModes = computed(() => MODES.filter(m => m.key !== 'direct-all' || more.value || mode.value === 'direct-all'))
const proxyPacks = RULE_PACKS.filter(p => p.target === 'proxy')
const fallbackExit = computed<OutboundRef | null>(() => exit.value ?? nodesStore.preferredRef() ?? null)

function onMode(v: ChoiceValue) {
  const m = v as ModeKey
  const needsNode = MODES.find(x => x.key === m)?.needsNode
  const node = exit.value ?? fallbackExit.value
  if (needsNode && !node)
    return
  emit('apply', switchMode(rules.value, props.device.defaultOutbound, m, node), `已切换为 ${MODE_LABELS[m]}`)
}

function onExit(v: OutboundRef | undefined) {
  if (!v || v === exit.value)
    return
  if (mode.value === 'custom')
    emit('apply', { rules: [...rules.value], defaultOutbound: v }, `默认出口改为 ${nodesStore.label(v)}`)
  else emit('apply', setRouteExit(rules.value, props.device.defaultOutbound, v), `已改为走 ${nodesStore.label(v)}`)
}

function togglePack(key: string) {
  const pack = getPack(key)
  const node = exit.value
  if (!pack || !node)
    return
  const has = packs.value.includes(key)
  if (has && packs.value.length === 1)
    return
  const notes = new Set(pack.rules.map(r => r.note))
  const next = has ? rules.value.filter(r => !notes.has(r.note)) : addPack(rules.value, pack, node)
  emit('apply', { rules: next, defaultOutbound: props.device.defaultOutbound }, has ? `「${pack.label}」不再走代理` : `「${pack.label}」改为走代理`)
}

const noNodes = computed(() => !nodesStore.nodes.some(n => n.enabled))
</script>

<template>
  <SectionCard title="上网方式" :description="sentence" :loading="saving">
    <div class="sy-stack">
      <a-alert v-if="mode === 'custom'" type="info" show-icon>
        <template #title>
          这台设备用的是自定义规则。选一种方式会替换掉预设的那几条规则，你自己加的例外会保留。
        </template>
      </a-alert>
      <ChoiceCardGroup :model-value="mode" aria-label="怎么上网" :columns="2" :disabled="saving" @change="onMode">
        <ChoiceCard
          v-for="m in shownModes"
          :key="m.key"
          :value="m.key"
          :title="m.label"
          :badge="m.recommended ? '推荐' : undefined"
          :description="MODE_DESC[m.key]"
          :disabled="m.needsNode && !fallbackExit"
          disabled-reason="需要先导入节点"
        />
      </ChoiceCardGroup>
      <a-button v-if="!more && mode !== 'direct-all'" type="link" size="small" class="sy-rs-link" @click="more = true">
        更多方式
      </a-button>

      <div v-if="mode === 'only-sites'" class="sy-rs-packs">
        <span class="text-body-sm sy-rs-muted">哪些服务走代理：</span>
        <button
          v-for="p in proxyPacks"
          :key="p.key"
          type="button"
          class="sy-chip sy-rs-pack"
          :class="{ 'sy-rs-pack--on': packs.includes(p.key) }"
          :aria-pressed="packs.includes(p.key)"
          :title="p.desc"
          :disabled="saving"
          @click="togglePack(p.key)"
        >
          <CheckOutlined v-if="packs.includes(p.key)" />{{ p.label }}
        </button>
      </div>

      <div v-if="mode !== 'direct-all'" class="sy-rs-exit">
        <label class="sy-rs-label" for="sy-rs-exit">{{ mode === 'custom' ? '没命中规则时走' : '走哪个节点' }}</label>
        <OutboundSelect
          id="sy-rs-exit"
          :value="mode === 'custom' ? device.defaultOutbound : (exit ?? undefined)"
          :nodes-only="mode !== 'custom'"
          :disabled="saving"
          class="w-full"
          @update:value="onExit"
        />
        <div v-if="noNodes && mode !== 'custom'" class="text-caption sy-rs-muted">
          没有可用的节点了，导入新节点后在这里选。
        </div>
      </div>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-rs-link {
  align-self: flex-start;
  height: auto;
  padding: 0;
}
.sy-rs-packs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sy-rs-pack {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font: inherit;
  cursor: pointer;
}
.sy-rs-pack--on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-rs-exit {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-width: 480px;
}
.sy-rs-label {
  font-weight: 600;
}
.sy-rs-muted {
  color: var(--sy-muted);
}
</style>
