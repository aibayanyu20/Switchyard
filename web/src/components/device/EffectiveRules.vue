<script setup lang="ts">
import type { EffectiveRulesResponse } from '@/api/types'
import { ArrowRightOutlined, ReloadOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import FailoverTags from '@/components/common/FailoverTags.vue'
import OutboundTag from '@/components/common/OutboundTag.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { isGlobalLayer, LAYER_META } from '@/utils/layers'
import { describeCondition } from '@/utils/rules'
import { subTargetLabel } from '@/utils/subscriptions'

/**
 * 生效规则预览: the merged 前置 → device → 规则方案 → node → global → external list from the server.
 * Read-only except the per-device 「这台设备不用」 toggle on global rows (emits exclude).
 */
const props = defineProps<{
  deviceId: number
  /** changes whenever something that affects the merged list was saved */
  version: string
  /** explain highlight: effective index (-1 = default outbound, null = none) + uncertain effective indices */
  highlight: { matched: number | null, uncertain: number[] } | null
  /** device rules have unsaved edits (preview shows the saved state) */
  dirty: boolean
  /** v0.11: global rule id whose exclusion is being saved */
  excluding?: number | null
}>()
const emit = defineEmits<{
  exclude: [ruleId: number, exclude: boolean]
  /** 去编辑 on a device rule: open the 分流规则 tab and flash that rule */
  editDeviceRule: [index: number]
}>()

const nodesStore = useNodesStore()
const relays = useRelaysStore()
const subs = useSubscriptionsStore()
const ruleSets = useRuleSetsStore()
void ruleSets.ensure()
/** v0.20: a 规则方案 target in the words of its page */
function targetText(t: string | undefined, profileId: number | undefined) {
  const groups = subs.profiles.find(p => p.id === profileId)?.groups ?? []
  return subTargetLabel(t, { server: id => relays.byId(id)?.name, ext: subs.extName, group: id => groups.find(g => g.id === id)?.name })
}
const data = shallowRef<EffectiveRulesResponse | null>(null)
const loading = ref(false)
const showOff = ref(false)

let pending: Promise<void> | null = null
function load() {
  pending = doLoad()
  return pending
}
async function doLoad() {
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
// excluded rows stay visible (so they can be restored); other disabled rows only on request
const shown = computed(() => showOff.value ? rows.value : rows.value.filter(r => r.rule.enabled || r.excluded))
const counts = computed(() => {
  const c = { pre: 0, device: 0, profile: 0, node: 0, global: 0, external: 0, excluded: 0 }
  for (const r of rows.value) {
    if (r.excluded)
      c.excluded++
    else if (r.rule.enabled)
      c[r.layer]++
  }
  return c
})
const offCount = computed(() => rows.value.filter(r => !r.rule.enabled && !r.excluded).length)

// 规则体检 「看这条」: highlight one row for a while and scroll to it
const focused = ref<number | null>(null)
let focusTimer: ReturnType<typeof setTimeout> | undefined
async function focusRow(effective: number) {
  if (loading.value && pending)
    await pending
  const row = rows.value[effective]
  if (row && !row.rule.enabled && !row.excluded)
    showOff.value = true
  focused.value = effective
  clearTimeout(focusTimer)
  focusTimer = setTimeout(() => (focused.value = null), 4000)
  await nextTick()
  document.getElementById(`sy-eff-${props.deviceId}-${effective}`)?.scrollIntoView({ behavior: 'smooth', block: 'center' })
}
defineExpose({ focusRow, reload: load })

function markOf(i: number): string {
  if (focused.value === i)
    return 'is-focused'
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
      <template v-if="counts.pre">
        <span class="sy-chip" :class="`sy-chip-${LAYER_META.pre.tone}`">前置 {{ counts.pre }}</span>
        <span class="color-ant-text-tertiary">→</span>
      </template>
      <span class="sy-chip sy-chip-accent">设备 {{ counts.device }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <template v-if="counts.profile">
        <span class="sy-chip" :class="`sy-chip-${LAYER_META.profile.tone}`">方案 {{ counts.profile }}</span>
        <span class="color-ant-text-tertiary">→</span>
      </template>
      <span class="sy-chip sy-chip-signal">节点 {{ counts.node }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <span class="sy-chip sy-chip-ok">全局 {{ counts.global }}</span>
      <span class="color-ant-text-tertiary">→</span>
      <template v-if="counts.external">
        <span class="sy-chip sy-chip-plain">外部订阅 {{ counts.external }}</span>
        <span class="color-ant-text-tertiary">→</span>
      </template>
      <span class="sy-chip sy-chip-plain">默认出口</span>
      <span v-if="counts.excluded" class="color-ant-text-tertiary">· 已排除 {{ counts.excluded }} 条全局规则</span>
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
        :id="`sy-eff-${deviceId}-${r.effective}`"
        :key="r.effective"
        class="sy-eff"
        :class="[markOf(r.effective), { 'is-off': !r.rule.enabled }]"
      >
        <span class="sy-chip" :class="`sy-chip-${LAYER_META[r.layer].tone}`">{{ r.layer === 'external' && r.source.extSubName ? `外部订阅 ${r.source.extSubName}` : LAYER_META[r.layer].tag }}</span>
        <span class="mono sy-idx">#{{ r.index + 1 }}</span>
        <div class="min-w-0">
          <div class="text-body-sm truncate">
            <span v-if="r.rule.note" class="font-500 mr-1.5">{{ r.rule.note }}</span>
            <span class="color-ant-text-secondary">{{ describeCondition(r.rule.match, ruleSets.label) }}</span>
          </div>
          <div class="text-caption color-ant-text-tertiary">
            <template v-if="r.layer === 'device'">
              设备自己的规则 ·
              <a href="#" @click.prevent="emit('editDeviceRule', r.index)">去「分流规则」编辑</a>
            </template>
            <template v-else-if="r.layer === 'profile'">
              {{ r.source.profilePrivate ? '专用规则方案' : '规则方案' }}「{{ r.source.profileName }}」里写的是「{{ targetText(r.target, r.source.profileId) }}」<span v-if="r.unresolved" class="sy-excl">，没有可用节点，已拦截</span> ·
              <router-link :to="{ name: 'rule-profile', params: { id: r.source.profileId }, query: { rule: String(r.rule.id) } }">去编辑</router-link>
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
              {{ r.layer === 'pre' ? '前置全局规则，排在设备规则之前' : '继承自全局规则' }} ·
              <router-link :to="{ name: 'rules' }">去编辑</router-link>
            </template>
            <span v-if="r.excluded" class="sy-excl"> · 已排除（这台设备不用）</span>
            <span v-else-if="!r.rule.enabled"> · 已停用</span>
            <template v-if="isGlobalLayer(r.layer) && r.rule.id">
              ·
              <a-button
                type="link"
                size="small"
                class="sy-excl-btn"
                :loading="excluding === r.rule.id"
                :disabled="excluding != null && excluding !== r.rule.id"
                @click="emit('exclude', r.rule.id, !r.excluded)"
              >
                {{ r.excluded ? '恢复' : '这台设备不用' }}
              </a-button>
            </template>
          </div>
        </div>
        <ArrowRightOutlined class="sy-arrow" />
        <span v-if="r.rule.backups?.length" class="sy-target sy-target-fo">
          <OutboundTag :value="r.rule.outbound" class="sy-target-tag" />
          <FailoverTags :primary="r.rule.outbound" :backups="r.rule.backups" :fastest="r.rule.fastest" />
        </span>
        <OutboundTag v-else :value="r.rule.outbound" class="sy-target" />
      </div>
      <div class="sy-eff sy-eff-default" :class="markOf(-1)">
        <span class="sy-chip sy-chip-plain">默认</span>
        <span />
        <div class="text-body-sm color-ant-text-secondary">
          以上都没命中时（默认出口）
        </div>
        <ArrowRightOutlined class="sy-arrow" />
        <span v-if="data.backupOutbounds?.length" class="sy-target sy-target-fo">
          <OutboundTag :value="data.defaultOutbound" class="sy-target-tag" />
          <FailoverTags :primary="data.defaultOutbound" :backups="data.backupOutbounds" />
        </span>
        <OutboundTag v-else :value="data.defaultOutbound" class="sy-target" />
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
.sy-eff.is-focused { border-color: var(--sy-warn); background: color-mix(in srgb, var(--sy-warn-soft) 50%, var(--sy-surface)); opacity: 1; }
.sy-excl { color: var(--sy-warn); }
.sy-excl-btn { height: auto; padding: 0; font-size: inherit; }
.sy-eff-default { border-style: dashed; }
.sy-eff-default.is-matched { border-style: solid; }
.sy-idx { color: var(--sy-faint); font-size: 12px; }
.sy-arrow { color: var(--sy-faint); font-size: 12px; }
.sy-target { max-width: 180px; }
/* v0.16: exit + 备用节点 tags (only rendered when the row has backups) */
.sy-target.sy-target-fo {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  max-width: 260px;
  min-width: 0;
}
.sy-target-fo .sy-target-tag { max-width: 180px; }

@media (max-width: 640px) {
  .sy-eff { grid-template-columns: auto 30px minmax(0, 1fr); }
  .sy-arrow { display: none; }
  .sy-target { grid-column: 3; justify-self: start; }
}
</style>
