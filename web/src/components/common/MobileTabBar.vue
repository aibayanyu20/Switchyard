<script setup lang="ts">
import { EllipsisOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { RouterLink } from 'vue-router'
import MoreSheet from './MoreSheet.vue'
import { navAriaLabel, useNav } from './nav'

/**
 * Phone bottom tabs: 首页 / 设备 / [旁路由, only while it is on] / 节点 / 服务器 / 更多 (sheet with
 * everything else). 更多 gets a warn dot when an item inside it needs attention.
 */
const { tabs, active, moreAttention } = useNav()
const moreActive = computed(() => !tabs.value.some(t => t.name === active.value))
const moreOpen = ref(false)
</script>

<template>
  <nav class="sy-tb" aria-label="主导航">
    <RouterLink
      v-for="t in tabs"
      :key="t.name"
      :to="{ name: t.name }"
      class="sy-tb-item"
      :class="{ 'sy-tb-item--on': active === t.name }"
      :aria-current="active === t.name ? 'page' : undefined"
      :aria-label="navAriaLabel(t)"
    >
      <span class="sy-tb-icon">
        <component :is="t.icon" />
        <span v-if="t.alert || t.dot" class="sy-tb-dot" :class="t.alert ? 'sy-tone-bad' : `sy-tone-${t.dot}`" aria-hidden="true" />
      </span>
      <span class="sy-tb-label">{{ t.short ?? t.label }}</span>
    </RouterLink>
    <button type="button" class="sy-tb-item" :class="{ 'sy-tb-item--on': moreActive }" aria-haspopup="dialog" :aria-label="moreAttention ? '更多，有需要处理的项目' : '更多'" @click="moreOpen = true">
      <span class="sy-tb-icon">
        <EllipsisOutlined />
        <span v-if="moreAttention" class="sy-tb-dot sy-tone-warn" aria-hidden="true" />
      </span>
      <span class="sy-tb-label">更多</span>
    </button>
    <MoreSheet v-model:open="moreOpen" />
  </nav>
</template>

<style scoped>
.sy-tb {
  position: fixed;
  inset: auto 0 0;
  z-index: 100;
  display: flex;
  height: calc(var(--sy-tabbar-h) + env(safe-area-inset-bottom));
  padding-bottom: env(safe-area-inset-bottom);
  background: var(--sy-surface);
  border-top: 1px solid var(--sy-line);
}
.sy-tb-item {
  flex: 1;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 2px;
  min-width: 0;
  border: 0;
  background: none;
  color: var(--sy-faint);
  font: inherit;
  text-decoration: none;
  cursor: pointer;
}
.sy-tb-item--on {
  color: var(--sy-accent);
}
.sy-tb-icon {
  position: relative;
  font-size: 20px;
  line-height: 1;
}
.sy-tb-dot {
  position: absolute;
  top: -1px;
  right: -5px;
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--tone);
  box-shadow: 0 0 0 2px var(--sy-surface);
}
.sy-tb-label {
  font-size: 12px;
  line-height: 16px;
  font-weight: 500;
}
</style>
