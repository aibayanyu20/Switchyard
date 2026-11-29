<script setup lang="ts">
import { computed } from 'vue'
import { formatBytes } from '@/utils/gateway'
import { quotaPercent, quotaTone } from '@/utils/subscriptions'

/** 「3.2 GB / 100 GB」 with a thin bar; quota 0 = 不限量 (no bar). */
const props = withDefaults(defineProps<{
  used: number
  /** bytes; 0 = unlimited */
  quota: number
  /** projected end-of-period use (servers): drawn as a faint marker */
  projected?: number
  compact?: boolean
}>(), { projected: 0, compact: false })

const pct = computed(() => quotaPercent(props.used, props.quota))
const tone = computed(() => quotaTone(pct.value))
const projPct = computed(() => (props.projected && props.quota ? Math.min(100, (props.projected / props.quota) * 100) : 0))
</script>

<template>
  <div class="sy-qb" :class="{ 'sy-qb--compact': compact }">
    <div class="sy-row text-body-sm min-w-0">
      <span class="font-500 mono">{{ formatBytes(used) }}</span>
      <span class="text-sy-faint">/ {{ quota ? formatBytes(quota) : '不限量' }}</span>
      <span v-if="quota" class="ml-auto text-caption" :class="tone === 'ok' ? 'text-sy-muted' : `text-sy-${tone}`">{{ pct }}%</span>
    </div>
    <div v-if="quota" class="sy-qb-track" role="progressbar" :aria-valuenow="pct" aria-valuemin="0" aria-valuemax="100">
      <div class="sy-qb-fill" :class="`sy-tone-${tone}`" :style="{ width: `${pct}%` }" />
      <div v-if="projPct > pct" class="sy-qb-proj" :style="{ left: `calc(${projPct}% - 1px)` }" :title="`按目前速度，本期结束约 ${formatBytes(projected)}`" />
    </div>
  </div>
</template>

<style scoped>
.sy-qb { display: grid; gap: 4px; min-width: 0; }
.sy-qb-track {
  position: relative;
  height: 6px;
  border-radius: 999px;
  background: var(--sy-sunken);
  overflow: hidden;
}
.sy-qb--compact .sy-qb-track { height: 4px; }
.sy-qb-fill {
  height: 100%;
  border-radius: 999px;
  background: var(--tone);
  transition: width .2s var(--sy-ease);
}
.sy-qb-proj {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 2px;
  background: var(--sy-warn);
  opacity: .7;
}
</style>
