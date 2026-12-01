<script setup lang="ts">
import type { Component } from 'vue'
import type { RouteLocationRaw } from 'vue-router'
import type { Tone } from '@/utils/status'
import { RouterLink } from 'vue-router'

/**
 * Small number tile; with `to` the whole tile is a link.
 * Optional (v0.16): `compact` = 12px padding and an 18px value (dense KPI rows on phones).
 */
defineProps<{
  label: string
  value: string | number
  sub?: string
  tone?: Tone
  to?: RouteLocationRaw
  icon?: Component
  compact?: boolean
}>()
</script>

<template>
  <component :is="to ? RouterLink : 'div'" :to="to" class="sy-st" :class="[tone ? `sy-tone-${tone}` : '', { 'sy-st--link': to, 'sy-st--compact': compact }]">
    <div class="sy-st-head">
      <span class="text-body-sm sy-st-label">{{ label }}</span>
      <component :is="icon" v-if="icon" class="sy-st-icon" aria-hidden="true" />
    </div>
    <div class="text-page sy-st-value mono">
      {{ value }}
    </div>
    <div v-if="sub" class="text-caption sy-st-sub">
      {{ sub }}
    </div>
  </component>
</template>

<style scoped>
.sy-st {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: inherit;
  text-decoration: none;
  transition: box-shadow .15s ease-out, border-color .15s ease-out;
}
.sy-st--link:hover {
  box-shadow: var(--sy-e1);
  border-color: var(--sy-line-strong);
}
.sy-st-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}
.sy-st-label {
  color: var(--sy-muted);
}
.sy-st-icon {
  color: var(--tone, var(--sy-faint));
}
.sy-st-value {
  font-size: 22px;
  color: var(--tone, var(--sy-fg));
}
.sy-st--compact {
  padding: 12px;
}
.sy-st--compact .sy-st-value {
  font-size: 18px;
  line-height: 26px;
}
.sy-st-sub {
  color: var(--sy-faint);
}
</style>
