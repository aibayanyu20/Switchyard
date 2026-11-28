<script setup lang="ts">
import type { OutboundRef } from '@/api/types'
import type { RouteChoice } from '@/components/onboarding/onboarding'
import type { ModeKey } from '@/utils/presets'
import { ArrowRightOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onBeforeUnmount, onMounted, watch } from 'vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import NodePicker from '@/components/onboarding/NodePicker.vue'
import { defaultNode, rulePreview } from '@/components/onboarding/onboarding'
import { useNodesStore } from '@/stores/nodes'
import { nodeRef } from '@/utils/outbound'
import { buildMode, MODES, RULE_PACKS } from '@/utils/presets'

/** Step 2 of the add-device wizard: 怎么上网. */
const model = defineModel<RouteChoice>({ required: true })

const nodesStore = useNodesStore()
const { nodes, loaded } = storeToRefs(nodesStore)

const mode = computed(() => MODES.find(m => m.key === model.value.mode) ?? MODES[0])
const usable = computed(() => nodes.value.filter(n => n.enabled))
const proxyPacks = RULE_PACKS.filter(p => p.target === 'proxy')
const NO_NODE: OutboundRef = 'node:0'

// coming back from the nodes page (opened in a new tab) picks up new nodes
function onFocus() {
  if (!usable.value.length)
    void nodesStore.load()
}
onMounted(() => {
  void nodesStore.ensure()
  window.addEventListener('focus', onFocus)
})
onBeforeUnmount(() => window.removeEventListener('focus', onFocus))

// pick the fastest node by default; drop a selection whose node disappeared
watch([usable, loaded], () => {
  const cur = model.value.node
  if (cur && usable.value.some(n => nodeRef(n.id) === cur))
    return
  const d = defaultNode(nodes.value)
  model.value = { ...model.value, node: d ? nodeRef(d.id) : undefined }
}, { immediate: true })

function set<K extends keyof RouteChoice>(k: K, v: RouteChoice[K]) {
  model.value = { ...model.value, [k]: v }
}

const preview = computed(() => {
  const m = model.value
  // node:0 = "not chosen yet" placeholder, rendered as a hint below
  const built = buildMode(m.mode, { node: m.node ?? NO_NODE, blockAds: m.blockAds, packs: m.packs })
  return rulePreview(built.rules, built.defaultOutbound, r => nodesStore.label(r))
})

const missingPacks = computed(() => mode.value.pickPacks && model.value.packs.length === 0)
</script>

<template>
  <div class="grid gap-5">
    <section>
      <div class="sy-wz-label">
        这台设备怎么上网？
      </div>
      <a-radio-group :value="model.mode" class="grid! gap-2 grid-cols-1 sm:grid-cols-2" @update:value="(v: ModeKey) => set('mode', v)">
        <a-radio v-for="m in MODES" :key="m.key" :value="m.key" class="sy-mode" :class="{ 'sy-mode-on': model.mode === m.key }">
          <div class="font-500 flex items-center gap-2">
            {{ m.label }}
            <a-tag v-if="m.recommended" color="blue" :bordered="false" class="m-0!">
              推荐
            </a-tag>
          </div>
          <div class="text-[12.5px] color-ant-text-tertiary leading-relaxed mt-0.5">
            {{ m.desc }}
          </div>
        </a-radio>
      </a-radio-group>
    </section>

    <section v-if="mode.needsNode">
      <div class="sy-wz-label">
        走哪个节点？
      </div>
      <template v-if="usable.length">
        <NodePicker :value="model.node" @update:value="(v: OutboundRef | undefined) => set('node', v)" />
        <div class="text-[12px] color-ant-text-tertiary mt-1.5">
          已按延迟从低到高排序；没测过的点“测速”。之后随时可以在设备详情里更换。
        </div>
      </template>
      <a-alert v-else-if="loaded" type="warning" show-icon>
        <template #title>
          还没有可用的节点
        </template>
        <template #description>
          <div class="leading-relaxed">
            “节点”是你的上游代理（机场订阅或自建服务器）。没有节点时只能直连。你可以先
            <RouterLink to="/nodes?import=1" target="_blank">
              导入节点
            </RouterLink>
            （在新标签页打开，导入后回到这里会自动刷新），或者先选“全部直连”把设备建好，之后再改。
          </div>
          <a-space class="mt-2" wrap>
            <a-button size="small" @click="nodesStore.load()">
              我已导入，刷新节点
            </a-button>
            <a-button size="small" type="primary" ghost @click="set('mode', 'direct-all')">
              改用“全部直连”继续
            </a-button>
          </a-space>
        </template>
      </a-alert>
      <a-skeleton v-else active :paragraph="{ rows: 1 }" />
    </section>

    <section v-if="mode.pickPacks">
      <div class="sy-wz-label">
        哪些服务走代理？<span class="font-400 color-ant-text-tertiary text-[12px]">（其他网站都直连）</span>
      </div>
      <a-checkbox-group :value="model.packs" class="grid! gap-2 grid-cols-1 sm:grid-cols-2" @update:value="(v: string[]) => set('packs', v)">
        <a-checkbox v-for="p in proxyPacks" :key="p.key" :value="p.key">
          <span class="font-500">{{ p.label }}</span>
          <div class="text-[12px] color-ant-text-tertiary leading-snug">
            {{ p.desc }}
          </div>
        </a-checkbox>
      </a-checkbox-group>
      <div v-if="missingPacks" class="text-[12px] color-ant-error mt-1">
        请至少勾选一项
      </div>
    </section>

    <section v-if="model.mode !== 'direct-all'" class="flex items-center gap-3">
      <a-switch :checked="model.blockAds" @update:checked="(v: unknown) => set('blockAds', !!v)" />
      <div>
        <div>同时拦截广告</div>
        <div class="text-[12px] color-ant-text-tertiary">
          屏蔽常见广告和跟踪网站。个别网站如果打不开，可以在设备详情里关掉这条规则。
        </div>
      </div>
    </section>

    <section class="sy-preview">
      <div class="sy-wz-label mb-2!">
        效果预览
        <span class="font-400 color-ant-text-tertiary text-[12px]">从上到下依次判断，先匹配到的生效</span>
      </div>
      <div class="grid gap-1.5">
        <div v-for="(l, i) in preview" :key="i" class="flex items-center gap-2 text-[13px]">
          <span class="min-w-[96px]">{{ l.subject }}</span>
          <ArrowRightOutlined class="color-ant-text-quaternary text-[11px]" />
          <span v-if="l.outbound === NO_NODE" class="color-ant-warning text-[12.5px]">（还没选节点）</span>
          <OutboundTag v-else :value="l.outbound" />
        </div>
      </div>
    </section>
  </div>
</template>

<style scoped>
.sy-wz-label {
  font-weight: 600;
  font-size: 13.5px;
  margin-bottom: 8px;
}
.sy-mode {
  align-items: flex-start;
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  transition: border-color 0.15s, background 0.15s;
}
.sy-mode:hover {
  border-color: var(--sy-accent);
}
.sy-mode-on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
}
.sy-preview {
  padding: 12px 14px;
  border-radius: 8px;
  background: var(--sy-sunken);
  border: 1px solid var(--sy-line);
}
</style>
