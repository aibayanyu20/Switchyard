<script setup lang="ts">
withDefaults(defineProps<{ size?: number, showText?: boolean }>(), { size: 22, showText: true })
</script>

<template>
  <span class="sy-brand">
    <span class="sy-brand-mark" :style="{ width: `${size + 8}px`, height: `${size + 8}px` }">
      <svg :width="size" :height="size" viewBox="0 0 24 24" fill="none" aria-hidden="true">
        <path d="M3 6h7c3 0 4 2 5.5 6S18 18 21 18" stroke="var(--sy-accent)" stroke-width="2.2" stroke-linecap="round" />
        <path d="M3 18h18M3 12h7" stroke="var(--sy-signal)" stroke-width="2.2" stroke-linecap="round" />
      </svg>
    </span>
    <span v-if="showText" class="sy-brand-text">Switchyard</span>
  </span>
</template>

<style scoped>
.sy-brand {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.sy-brand-mark {
  flex: none;
  display: grid;
  place-items: center;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-brand-text {
  font-size: 16px;
  line-height: 24px;
  font-weight: 600;
  letter-spacing: .2px;
  color: var(--sy-fg);
  white-space: nowrap;
}
</style>
