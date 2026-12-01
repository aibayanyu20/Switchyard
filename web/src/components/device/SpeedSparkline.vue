<script setup lang="ts">
import type { SpeedSample } from '@/utils/speed'
import { computed } from 'vue'
import { sparkPath } from '@/utils/speed'

/** v0.16: 96×24 sparkline of the device's recent speed (down solid accent, up muted). */
const props = withDefaults(defineProps<{ samples: readonly SpeedSample[], width?: number, height?: number }>(), {
  width: 96,
  height: 24,
})
const down = computed(() => sparkPath(props.samples, props.width, props.height, 'down'))
const up = computed(() => sparkPath(props.samples, props.width, props.height, 'up'))
</script>

<template>
  <svg
    v-if="samples.length >= 2"
    class="sy-spark"
    :width="width"
    :height="height"
    :viewBox="`0 0 ${width} ${height}`"
    role="img"
    aria-label="最近 2 分钟网速"
  >
    <polyline :points="up" class="sy-spark-up" />
    <polyline :points="down" class="sy-spark-down" />
  </svg>
</template>

<style scoped>
.sy-spark {
  display: inline-block;
  flex: none;
  vertical-align: middle;
  overflow: visible;
}
.sy-spark polyline {
  fill: none;
  stroke-width: 1.5;
  stroke-linejoin: round;
  stroke-linecap: round;
}
.sy-spark-down { stroke: var(--sy-accent); }
.sy-spark-up { stroke: var(--sy-muted); stroke-dasharray: 3 2; }
</style>
