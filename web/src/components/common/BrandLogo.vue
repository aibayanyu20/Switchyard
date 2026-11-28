<script setup lang="ts">
withDefaults(defineProps<{ size?: number, showText?: boolean }>(), { size: 20, showText: true })
</script>

<template>
  <span class="inline-flex items-center gap-2 font-600 text-[15px] tracking-[0.2px] color-ant-text-heading">
    <svg :width="size" :height="size" viewBox="0 0 24 24" fill="none" aria-hidden="true">
      <path d="M3 6h7c3 0 4 2 5.5 6S18 18 21 18" stroke="var(--sy-accent)" stroke-width="2.2" stroke-linecap="round" />
      <path d="M3 18h18M3 12h7" stroke="var(--sy-signal)" stroke-width="2.2" stroke-linecap="round" />
    </svg>
    <span v-if="showText">Switchyard</span>
  </span>
</template>
