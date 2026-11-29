<script setup lang="ts">
import type { CatalogEntry, InboundInput } from '@/api/types'
import type { RealityCheckFn } from './types'
import { computed } from 'vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import { specFromEntry } from '@/utils/servers'
import ProtocolCard from './ProtocolCard.vue'

/**
 * 选择协议: recommended cards first (推荐 tag + reason), the rest under 「更多协议」.
 * v-model = selected specs keyed by catalog id (one per protocol choice).
 */
const props = withDefaults(defineProps<{
  entries: CatalogEntry[]
  unsupported?: string[]
  checkReality?: RealityCheckFn
  hidePort?: boolean
  /** shown above the list */
  showTip?: boolean
}>(), { unsupported: () => [], hidePort: false, showTip: true })
const model = defineModel<Record<string, InboundInput>>({ required: true })

const recommended = computed(() => props.entries.filter(e => e.recommended))
const rest = computed(() => props.entries.filter(e => !e.recommended))
const moreCount = computed(() => rest.value.filter(e => model.value[e.id]).length)

function toggle(e: CatalogEntry, on: boolean) {
  const next = { ...model.value }
  if (on)
    next[e.id] = next[e.id] ?? specFromEntry(e)
  else delete next[e.id]
  model.value = next
}
</script>

<template>
  <div class="grid gap-3">
    <div v-if="showTip" class="text-body-sm text-sy-muted">
      可以多选：同一台服务器同时提供多个协议，生成多个节点，互为备用。
    </div>
    <ProtocolCard
      v-for="e in recommended"
      :key="e.id"
      :entry="e"
      :selected="!!model[e.id]"
      :spec="model[e.id] ?? null"
      :check-reality="checkReality"
      :hide-port="hidePort"
      @update:selected="v => toggle(e, v)"
    />
    <AdvancedSection storage-key="server-more-protocols" title="更多协议" :count="moreCount || undefined">
      <div class="grid gap-3">
        <ProtocolCard
          v-for="e in rest"
          :key="e.id"
          :entry="e"
          :selected="!!model[e.id]"
          :spec="model[e.id] ?? null"
          :check-reality="checkReality"
          :hide-port="hidePort"
          @update:selected="v => toggle(e, v)"
        />
        <div v-if="unsupported.length" class="text-caption text-sy-faint">
          暂不支持：{{ unsupported.join('、') }}
        </div>
      </div>
    </AdvancedSection>
  </div>
</template>
