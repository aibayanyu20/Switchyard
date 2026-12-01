<script setup lang="ts">
import type { NavItem } from './nav'
import { MenuFoldOutlined, MenuUnfoldOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import AccountMenu from './AccountMenu.vue'
import BrandLogo from './BrandLogo.vue'
import HealthPill from './HealthPill.vue'
import LiveIndicator from './LiveIndicator.vue'
import { NAV_SECTIONS, navAriaLabel, useNav } from './nav'

/**
 * Desktop navigation: expanded (232px) or a 64px icon rail with tooltips.
 * v0.16: grouped as 首页 · 接入 · 线路 · 运营 · 高级, 系统设置 pinned at the bottom; the rail
 * shows dividers instead of headings and a status dot on any item that has one.
 */
const props = defineProps<{ rail: boolean }>()
const emit = defineEmits<{ toggle: [] }>()

const { items, active } = useNav()
const sections = computed(() => NAV_SECTIONS
  .filter(s => s.key !== 'system')
  .map(s => ({ ...s, items: items.value.filter(i => i.section === s.key) }))
  .filter(s => s.items.length))
const bottom = computed(() => items.value.filter(i => i.section === 'system'))

function tip(i: NavItem): string | undefined {
  if (!props.rail)
    return undefined
  const extra = i.alert ? ' · 所有节点都连不上' : i.count ? ` · ${i.count}` : i.dotLabel ? ` · ${i.dotLabel}` : ''
  return `${i.label}${extra}`
}
/** small corner dot on the rail icon */
function miniTone(i: NavItem): string | null {
  if (i.alert)
    return 'bad'
  if (i.dot)
    return i.dot
  if (i.countTone === 'warn' && i.count)
    return 'warn'
  return null
}
</script>

<template>
  <nav class="sy-sb" :class="{ 'sy-sb--rail': rail }" aria-label="主导航">
    <div class="sy-sb-brand">
      <RouterLink :to="{ name: 'overview' }" aria-label="Switchyard 首页" class="sy-sb-brandlink">
        <BrandLogo :show-text="!rail" />
      </RouterLink>
    </div>

    <div class="sy-sb-scroll">
      <div v-for="(s, si) in sections" :key="s.key" class="sy-sb-section">
        <div v-if="si > 0 && (rail || s.label)" class="sy-sb-group" :class="{ 'sy-sb-group--rail': rail }" :role="rail ? 'separator' : undefined">
          <span v-if="!rail">{{ s.label }}</span>
        </div>
        <ul class="sy-sb-list" :aria-label="s.label">
          <li v-for="i in s.items" :key="i.name">
            <a-tooltip :title="tip(i)" placement="right">
              <RouterLink
                :to="{ name: i.name }"
                class="sy-sb-item"
                :class="{ 'sy-sb-item--on': active === i.name }"
                :aria-current="active === i.name ? 'page' : undefined"
                :aria-label="navAriaLabel(i)"
              >
                <span class="sy-sb-icon" aria-hidden="true">
                  <component :is="i.icon" />
                  <span v-if="rail && miniTone(i)" class="sy-sb-mini" :class="`sy-tone-${miniTone(i)}`" />
                </span>
                <template v-if="!rail">
                  <span class="sy-sb-label" aria-hidden="true">{{ i.label }}</span>
                  <span v-if="i.alert" class="sy-sb-dot sy-tone-bad" aria-hidden="true" />
                  <span v-else-if="i.dot" class="sy-sb-dot" :class="`sy-tone-${i.dot}`" aria-hidden="true" />
                  <span v-if="i.count" class="sy-sb-count" :class="{ 'sy-sb-count--warn': i.countTone === 'warn' }" aria-hidden="true">{{ i.count }}</span>
                </template>
              </RouterLink>
            </a-tooltip>
          </li>
        </ul>
      </div>
    </div>

    <ul class="sy-sb-list sy-sb-bottom">
      <li v-for="i in bottom" :key="i.name">
        <a-tooltip :title="tip(i)" placement="right">
          <RouterLink :to="{ name: i.name }" class="sy-sb-item" :class="{ 'sy-sb-item--on': active === i.name }" :aria-current="active === i.name ? 'page' : undefined" :aria-label="navAriaLabel(i)">
            <span class="sy-sb-icon" aria-hidden="true"><component :is="i.icon" /></span>
            <span v-if="!rail" class="sy-sb-label" aria-hidden="true">{{ i.label }}</span>
          </RouterLink>
        </a-tooltip>
      </li>
    </ul>

    <footer class="sy-sb-foot">
      <div class="sy-sb-status" :class="{ 'sy-sb-status--rail': rail }">
        <HealthPill :compact="rail" />
        <LiveIndicator :compact="rail" />
      </div>
      <div class="sy-sb-footrow" :class="{ 'sy-sb-footrow--rail': rail }">
        <AccountMenu :compact="rail" :placement="rail ? 'rightBottom' : 'topLeft'" />
        <a-tooltip :title="rail ? '展开侧边栏' : '收起侧边栏'" :placement="rail ? 'right' : 'top'">
          <a-button type="text" size="small" :aria-label="rail ? '展开侧边栏' : '收起侧边栏'" @click="emit('toggle')">
            <template #icon>
              <MenuUnfoldOutlined v-if="rail" />
              <MenuFoldOutlined v-else />
            </template>
          </a-button>
        </a-tooltip>
      </div>
    </footer>
  </nav>
</template>

<style scoped>
.sy-sb {
  display: flex;
  flex-direction: column;
  height: 100%;
  padding: 0 12px 12px;
}
.sy-sb--rail {
  padding-inline: 10px;
}
.sy-sb-brand {
  display: flex;
  align-items: center;
  height: 60px;
  padding-inline: 6px;
}
.sy-sb--rail .sy-sb-brand {
  justify-content: center;
  padding: 0;
}
.sy-sb-brandlink {
  display: inline-flex;
  min-width: 0;
  text-decoration: none;
}
.sy-sb-scroll {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  overflow-x: hidden;
}
.sy-sb-list {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-sb-item {
  display: flex;
  align-items: center;
  gap: 10px;
  height: 40px;
  padding: 0 10px;
  border-radius: var(--sy-radius-md);
  color: var(--sy-muted);
  font-size: 14px;
  font-weight: 500;
  text-decoration: none;
  transition: background-color .15s ease-out, color .15s ease-out;
}
.sy-sb--rail .sy-sb-item {
  justify-content: center;
  padding: 0;
}
.sy-sb-item:hover {
  background: var(--sy-sunken);
  color: var(--sy-fg);
}
.sy-sb-item--on,
.sy-sb-item--on:hover {
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-sb-icon {
  position: relative;
  display: inline-grid;
  place-items: center;
  width: 20px;
  font-size: 16px;
}
.sy-sb-mini {
  position: absolute;
  top: -2px;
  right: -4px;
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--tone);
  box-shadow: 0 0 0 2px var(--sy-surface);
}
.sy-sb-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.sy-sb-dot {
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--tone);
}
.sy-sb-count {
  flex: none;
  min-width: 22px;
  padding: 0 6px;
  border-radius: 999px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 12px;
  line-height: 20px;
  text-align: center;
  font-variant-numeric: tabular-nums;
}
.sy-sb-count--warn,
.sy-sb-item--on .sy-sb-count--warn {
  background: var(--sy-warn-soft);
  color: var(--sy-warn);
}
.sy-sb-item--on .sy-sb-count:not(.sy-sb-count--warn) {
  background: var(--sy-surface);
  color: var(--sy-accent);
}
.sy-sb-group {
  margin: 14px 10px 4px;
  color: var(--sy-faint);
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  letter-spacing: .5px;
}
.sy-sb-group--rail {
  height: 1px;
  margin: 12px 8px;
  background: var(--sy-line);
}
.sy-sb-bottom {
  padding-top: 8px;
  border-top: 1px solid var(--sy-line);
}
.sy-sb-foot {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin-top: 8px;
}
.sy-sb--rail .sy-sb-foot {
  align-items: center;
}
.sy-sb-status {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
}
.sy-sb-status :deep(.sy-li) {
  align-self: flex-start;
  margin-inline-start: 6px;
}
.sy-sb-status--rail {
  align-items: center;
}
.sy-sb-status--rail :deep(.sy-li) {
  align-self: center;
  margin: 0;
}
.sy-sb-footrow {
  display: flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}
.sy-sb-footrow > :first-child {
  flex: 1;
  min-width: 0;
}
.sy-sb-footrow--rail {
  flex-direction: column;
}
</style>
