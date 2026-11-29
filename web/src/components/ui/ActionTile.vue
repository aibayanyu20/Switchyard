<script setup lang="ts">
import type { Component } from 'vue'
import type { RouteLocationRaw } from 'vue-router'
import { RightOutlined } from '@antdv-next/icons'
import { RouterLink } from 'vue-router'

/** Big shortcut tile (home page). With `to` it navigates; it always emits click. */
defineProps<{
  icon: Component
  title: string
  desc?: string
  to?: RouteLocationRaw
}>()
const emit = defineEmits<{ click: [e: MouseEvent] }>()
</script>

<template>
  <component
    :is="to ? RouterLink : 'button'"
    :to="to"
    :type="to ? undefined : 'button'"
    class="sy-at"
    @click="(e: MouseEvent) => emit('click', e)"
  >
    <span class="sy-at-icon" aria-hidden="true">
      <component :is="icon" />
    </span>
    <span class="sy-at-text">
      <span class="sy-at-title">{{ title }}</span>
      <span v-if="desc" class="text-caption sy-at-desc">{{ desc }}</span>
    </span>
    <RightOutlined class="sy-at-chev" aria-hidden="true" />
  </component>
</template>

<style scoped>
.sy-at {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  text-align: start;
  text-decoration: none;
  cursor: pointer;
  transition: box-shadow .15s ease-out, border-color .15s ease-out;
}
.sy-at:hover {
  box-shadow: var(--sy-e1);
  border-color: var(--sy-line-strong);
  color: var(--sy-fg);
}
.sy-at-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 18px;
}
.sy-at-text {
  flex: 1;
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.sy-at-title {
  font-weight: 600;
}
.sy-at-desc {
  color: var(--sy-muted);
}
.sy-at-chev {
  flex: none;
  font-size: 12px;
  color: var(--sy-faint);
}
</style>
