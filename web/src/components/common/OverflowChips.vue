<script setup lang="ts">
import { computed } from 'vue'

/** Shows the first `max` chips, then "+K" with a popover listing the rest. */
const props = withDefaults(defineProps<{
  items: string[]
  max?: number
  /** text shown when items is empty */
  empty?: string
  /** chip style class suffix (sy-chip-*) */
  tone?: 'plain' | 'accent' | 'ok' | 'warn' | 'bad'
}>(), { max: 4, empty: '', tone: 'plain' })

const shown = computed(() => props.items.slice(0, props.max))
const rest = computed(() => props.items.slice(props.max))
</script>

<template>
  <div class="sy-oc">
    <template v-if="items.length">
      <span v-for="(it, i) in shown" :key="i" class="sy-chip" :class="`sy-chip-${tone}`" :title="it">{{ it }}</span>
      <a-popover v-if="rest.length" placement="bottom" :title="`其余 ${rest.length} 项`">
        <template #content>
          <div class="sy-oc-pop">
            <span v-for="(it, i) in rest" :key="i" class="sy-chip" :class="`sy-chip-${tone}`" :title="it">{{ it }}</span>
          </div>
        </template>
        <button type="button" class="sy-oc-more" :aria-label="`还有 ${rest.length} 项`">
          +{{ rest.length }}
        </button>
      </a-popover>
    </template>
    <span v-else class="sy-oc-empty">{{ empty }}</span>
  </div>
</template>

<style scoped>
.sy-oc {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  min-width: 0;
}
.sy-oc-pop {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  max-width: 320px;
}
.sy-oc-more {
  padding: 0 6px;
  border: 0;
  border-radius: var(--sy-radius-sm);
  background: transparent;
  color: var(--sy-muted);
  font: inherit;
  font-size: 12px;
  line-height: 22px;
  cursor: pointer;
}
.sy-oc-more:hover,
.sy-oc-more:focus-visible {
  background: var(--sy-surface);
  color: var(--sy-accent);
}
.sy-oc-empty {
  font-size: 13px;
  color: var(--sy-faint);
}
</style>
