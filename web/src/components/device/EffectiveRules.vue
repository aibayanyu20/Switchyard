<script setup lang="ts">
import type { EffectiveRulesResponse } from '@/api/types'
import { ArrowRightOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { LAYER_META } from '@/utils/layers'
import { describeCondition } from '@/utils/rules'

/** 生效规则预览: the merged device → node → global list from the server, read-only. */
const props = defineProps<{
  deviceId: number
  /** changes whenever something that affects the merged list was saved */
  version: string
  /** explain highlight: effective index (-1 = default outbound, null = none) + uncertain effective indices */
  highlight: { matched: number | null, uncertain: number[] } | null
  /** device rules have unsaved edits (preview shows the saved state) */
  dirty: boolean
}>()

const nodesStore = useNodesStore()
const data = shallowRef<EffectiveRulesResponse | null>(null)
const loading = ref(false)
const showOff = ref(false)

async function load() {
  loading.value = true
  try {
    data.value = await devicesApi.effectiveRules(props.deviceId)
  }
  catch {
    data.value = null
  }
  finally {
    loading.value = false
  }
}
watch(() => [props.deviceId, props.version] as const, load, { immediate: true })

const rows = computed(() => (data.value?.rules ?? []).map((r, i) => ({ ...r, effective: i })))
const shown = computed(() => showOff.value ? rows.value : rows.value.filter(r => r.rule.enabled))
const counts = computed(() => {
  const c = { device: 0, node: 0, global: 0, external: 0 }
  for (const r of rows.value) {
    if (r.rule.enabled)
      c[r.layer]++
  }
  return c
})
const offCount = computed(() => rows.value.filter(r => !r.rule.enabled).length)

function markOf(i: number): string {
  const h = props.highlight
  if (!h)
    return ''
  if (h.matched === i)
    return 'is-matched'
  return h.uncertain.includes(i) ? 'is-uncertain' : ''
}
</script>

<template>
  <SectionCard title="生效规则预览" description="合并后的完整顺序，越靠上越优先">
    <template #extra>
      <a-button type="text" size="small" :loading="loading" aria-label="刷新" @click="load">
        <template #icon>
          <ReloadOutlined />
        </template>
      </a-button>
    </template>

    <div class="flex flex-wrap items-center gap-1.5 mb-3 text-caption">
      <span class="sy-chip sy-chip-accent">设备 {{ counts.device }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <span class="sy-chip sy-chip-signal">节点 {{ counts.node }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <span class="sy-chip sy-chip-ok">全局 {{ counts.global }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <template v-if="counts.external">
        <span class="sy-chip sy-chip-plain">外部订阅 {{ counts.external }}</span>
        <span class="color-ant-text-tertiary">→</span>
      </template>
      <span class="sy-chip sy-chip-plain">默认出口</span>
      <span class="flex-1" />
      <a-checkbox v-if="offCount" v-model:checked="showOff">
        <span class="text-caption">显示已停用（{{ offCount }}）</span>
      </a-checkbox>
    </div>
    <div v-if="data && !data.inheritNodeRules" class="text-caption color-ant-text-tertiary mb-1">
      · 这台设备没有继承节点规则
    </div>
    <div v-if="data && !data.inheritGlobalRules" class="text-caption color-ant-text-tertiary mb-1">
      · 这台设备没有继承全局规则
    </div>
    <a-alert v-if="dirty" type="warning" show-icon class="mb-2" title="设备规则有未保存的修改，这里显示的是已保存的规则" />

    <a-skeleton v-if="!data && loading" active :paragraph="{ rows: 3 }" />
    <div v-else-if="data" class="grid gap-1.5">
      <div
        v-for="r in shown"
        :key="r.effective"
        class="sy-eff"
        :class="[markOf(r.effective), { 'is-off': !r.rule.enabled }]"
      >
        <span class="sy-chip" :class="`sy-chip-${LAYER_META[r.layer].tone}`">{{ r.layer === 'external' && r.source.extSubName ? `外部订阅 ${r.source.extSubName}` : LAYER_META[r.layer].tag }}</span>
        <span class="mono sy-idx">#{{ r.index + 1 }}</span>
        <div class="min-w-0">
          <div class="text-body-sm truncate">
            <span v-if="r.rule.note" class="font-500 mr-1.5">{{ r.rule.note }}</span>
            <span class="color-ant-text-secondary">{{ describeCondition(r.rule.match) }}</span>
          </div>
          <div class="text-caption color-ant-text-tertiary">
            <template v-if="r.layer === 'device'">
              设备规则，在上方「分流规则」里编辑
            </template>
            <template v-else-if="r.layer === 'node'">
              继承自节点「{{ r.source.nodeName || nodesStore.label(`node:${r.source.nodeId}`) }}」·
              <router-link :to="{ name: 'nodes', query: { rules: String(r.source.nodeId ?? '') } }">去编辑</router-link>
            </template>
            <template v-else-if="r.layer === 'external'">
              来自外部订阅「{{ r.source.extSubName || `#${r.source.extSubId}` }}」，优先级最低 ·
              <router-link :to="{ name: 'subscriptions', query: { tab: 'external' } }">去查看</router-link>
            </template>
            <template v-else>
              继承自全局规则 ·
              <router-link :to="{ name: 'rules' }">去编辑</router-link>
            </template>
            <span v-if="!r.rule.enabled"> · 已停用</span>
          </div>
        </div>
        <ArrowRightOutlined class="sy-arrow" />
        <OutboundTag :value="r.rule.outbound" class="sy-target" />
      </div>
      <div class="sy-eff sy-eff-default" :class="markOf(-1)">
        <span class="sy-chip sy-chip-plain">默认</span>
        <span />
        <div class="text-body-sm color-ant-text-secondary">
          以上都没命中时（默认出口）
        </div>
        <ArrowRightOutlined class="sy-arrow" />
        <OutboundTag :value="data.defaultOutbound" class="sy-target" />
      </div>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-eff {
  display: grid;
  grid-template-columns: auto 34px minmax(0, 1fr) 16px auto;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.sy-eff.is-off { opacity: .55; }
.sy-eff.is-matched { border-color: var(--sy-accent); background: var(--sy-accent-soft); }
.sy-eff.is-uncertain { border-color: var(--sy-signal); background: var(--sy-signal-soft); }
.sy-eff-default { border-style: dashed; }
.sy-eff-default.is-matched { border-style: solid; }
.sy-idx { color: var(--sy-faint); font-size: 12px; }
.sy-arrow { color: var(--sy-faint); font-size: 12px; }
.sy-target { max-width: 180px; }

@media (max-width: 640px) {
  .sy-eff { grid-template-columns: auto 30px minmax(0, 1fr); }
  .sy-arrow { display: none; }
  .sy-target { grid-column: 3; justify-self: start; }
}
</style>
