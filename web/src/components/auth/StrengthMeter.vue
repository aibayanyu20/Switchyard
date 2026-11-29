<script setup lang="ts">
import { computed } from 'vue'
import { STRENGTH_LABELS, strength } from '@/utils/password'

/** 4-segment password strength bar: 太短 / 弱 / 还行 / 强. */
const props = defineProps<{ password: string }>()

const level = computed(() => strength(props.password))
const label = computed(() => STRENGTH_LABELS[level.value] ?? '')
const tone = computed(() => (['bad', 'warn', 'accent', 'ok'] as const)[level.value])
/** segments lit: 太短 lights one (only when something is typed) */
const lit = computed(() => props.password ? level.value + 1 : 0)
</script>

<template>
  <div class="sy-sm" :class="`sy-sm--${tone}`" aria-live="polite">
    <div class="sy-sm-bar" aria-hidden="true">
      <span v-for="i in 4" :key="i" class="sy-sm-seg" :class="{ 'sy-sm-seg--on': i <= lit }" />
    </div>
    <span v-if="password" class="text-caption sy-sm-label">密码强度：{{ label }}</span>
  </div>
</template>

<style scoped>
.sy-sm {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-top: 6px;
}
.sy-sm-bar {
  flex: 1;
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: 4px;
}
.sy-sm-seg {
  height: 4px;
  border-radius: 999px;
  background: var(--sy-line);
  transition: background-color .15s ease-out;
}
.sy-sm--bad .sy-sm-seg--on { background: var(--sy-bad); }
.sy-sm--warn .sy-sm-seg--on { background: var(--sy-warn); }
.sy-sm--accent .sy-sm-seg--on { background: var(--sy-accent); }
.sy-sm--ok .sy-sm-seg--on { background: var(--sy-ok); }
.sy-sm-label {
  flex: none;
  min-width: 84px;
  text-align: end;
  color: var(--sy-muted);
}
</style>
