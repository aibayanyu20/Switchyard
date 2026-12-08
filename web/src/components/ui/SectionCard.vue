<script setup lang="ts">
import { DownOutlined } from '@antdv-next/icons'
import { ref, useId } from 'vue'

/**
 * The one card/panel shell. variant: default (surface + border), inset (sunken, no border —
 * replaces local tinted panels), plain (no chrome, just the title row). `loading` shows a 2px
 * progress line on top and keeps the content.
 */
const props = withDefaults(defineProps<{
  title?: string
  description?: string
  variant?: 'default' | 'inset' | 'plain'
  collapsible?: boolean
  defaultOpen?: boolean
  loading?: boolean
  id?: string
}>(), { variant: 'default', collapsible: false, defaultOpen: true, loading: false })

const open = ref(props.defaultOpen)
const bodyId = useId()

function toggle() {
  if (props.collapsible)
    open.value = !open.value
}
defineExpose({ open: () => (open.value = true), close: () => (open.value = false) })
</script>

<template>
  <section :id="id" class="sy-sc" :class="[`sy-sc--${variant}`, { 'sy-sc--closed': collapsible && !open }]">
    <div v-if="loading" class="sy-sc-progress" role="progressbar" aria-label="加载中" />
    <header v-if="title || $slots.title || $slots.extra" class="sy-sc-head">
      <component
        :is="collapsible ? 'button' : 'div'"
        class="sy-sc-titlebox"
        :type="collapsible ? 'button' : undefined"
        :aria-expanded="collapsible ? open : undefined"
        :aria-controls="collapsible ? bodyId : undefined"
        @click="toggle"
      >
        <DownOutlined v-if="collapsible" class="sy-sc-chev" :class="{ 'sy-sc-chev--open': open }" aria-hidden="true" />
        <span class="sy-sc-titles">
          <span v-if="title || $slots.title" class="text-title sy-sc-title"><slot name="title">{{ title }}</slot></span>
          <span v-if="description" class="text-body-sm sy-sc-desc">{{ description }}</span>
        </span>
      </component>
      <div v-if="$slots.extra" class="sy-sc-extra">
        <slot name="extra" />
      </div>
    </header>
    <div v-show="!collapsible || open" :id="bodyId" class="sy-sc-body" :class="{ 'sy-sc-body--flush': !title && !$slots.title && !$slots.extra }">
      <slot />
    </div>
    <footer v-if="$slots.footer && (!collapsible || open)" class="sy-sc-foot">
      <slot name="footer" />
    </footer>
  </section>
</template>

<style scoped>
.sy-sc {
  position: relative;
  min-width: 0;
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-sc--default {
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  padding: 20px;
}
.sy-sc--inset {
  background: var(--sy-sunken);
  padding: 16px;
}
.sy-sc--plain {
  padding: 0;
  overflow: visible;
}
@media (max-width: 767px) {
  .sy-sc--default { padding: 16px; }
}
.sy-sc-progress {
  position: absolute;
  inset: 0 0 auto;
  height: 2px;
  background: linear-gradient(90deg, transparent, var(--sy-accent), transparent);
  background-size: 50% 100%;
  background-repeat: no-repeat;
  animation: sy-sc-load 1.1s linear infinite;
}
@keyframes sy-sc-load {
  from { background-position: -50% 0; }
  to { background-position: 150% 0; }
}
.sy-sc-head {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 8px 12px;
  margin-bottom: 16px;
}
.sy-sc--closed .sy-sc-head {
  margin-bottom: 0;
}
.sy-sc-titlebox {
  flex: 1 1 200px;
  display: flex;
  align-items: flex-start;
  gap: 8px;
  min-width: 0;
  padding: 0;
  border: 0;
  background: none;
  color: inherit;
  font: inherit;
  text-align: start;
}
button.sy-sc-titlebox {
  cursor: pointer;
}
.sy-sc-titles {
  display: flex;
  flex-direction: column;
  min-width: 0;
}
.sy-sc-title {
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-sc-desc {
  margin-top: 2px;
  color: var(--sy-muted);
}
.sy-sc-chev {
  margin-top: 6px;
  font-size: 12px;
  color: var(--sy-faint);
  transform: rotate(-90deg);
  transition: transform .2s ease-out;
}
.sy-sc-chev--open {
  transform: none;
}
.sy-sc-extra {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-inline-start: auto;
}
.sy-sc-body {
  min-width: 0;
}
.sy-sc-foot {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  gap: 8px;
  margin-top: 16px;
  padding-top: 16px;
  border-top: 1px solid var(--sy-line);
}
</style>
