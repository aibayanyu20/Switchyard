<script setup lang="ts">
import type { RouteLocationRaw } from 'vue-router'
import { ArrowLeftOutlined, EllipsisOutlined } from '@antdv-next/icons'
import { onBeforeUnmount, watchEffect } from 'vue'
import { useMediaQuery } from '@/composables/useMediaQuery'
import { useUiStore } from '@/stores/ui'

/**
 * Page title row. Slots: primary (at most ONE primary button), extra (secondary actions;
 * folded into a ⋯ popover on phones), tabs (below the title). On phones the title itself is
 * shown by MobileTopBar, so only sub + actions render here.
 * Spacing: 20px below the header whether or not it sits inside a `sy-stack`.
 */
const props = defineProps<{
  title: string
  sub?: string
  back?: RouteLocationRaw
  /** detail / form pages: 880px content width */
  narrow?: boolean
}>()

const ui = useUiStore()
const mobile = useMediaQuery('(max-width: 767px)')

watchEffect(() => {
  ui.pageTitle = props.title
  ui.pageBack = props.back ?? null
})
onBeforeUnmount(() => {
  if (ui.pageTitle === props.title) {
    ui.pageTitle = null
    ui.pageBack = null
  }
})
</script>

<template>
  <header class="sy-ph" :class="{ 'sy-ph--narrow': narrow }">
    <div class="sy-ph-row">
      <div class="sy-ph-text">
        <div v-if="!mobile" class="sy-ph-title-row">
          <RouterLink v-if="back" :to="back" class="sy-ph-back" aria-label="返回">
            <ArrowLeftOutlined />
          </RouterLink>
          <h1 class="text-page sy-ph-title">
            {{ title }}
          </h1>
          <slot name="title-extra" />
        </div>
        <p v-if="sub" class="text-body-sm sy-ph-sub">
          {{ sub }}
        </p>
      </div>
      <div v-if="$slots.primary || $slots.extra" class="sy-ph-actions">
        <template v-if="$slots.extra">
          <a-popover v-if="mobile" trigger="click" placement="bottomRight">
            <template #content>
              <div class="sy-ph-more">
                <slot name="extra" />
              </div>
            </template>
            <a-button aria-label="更多操作">
              <template #icon>
                <EllipsisOutlined />
              </template>
            </a-button>
          </a-popover>
          <slot v-else name="extra" />
        </template>
        <slot name="primary" />
      </div>
    </div>
    <div v-if="$slots.tabs" class="sy-ph-tabs">
      <slot name="tabs" />
    </div>
  </header>
</template>

<style scoped>
.sy-ph {
  margin-bottom: 20px;
}
/* inside a sy-stack (gap 16) keep the same 20px rhythm under the header */
:global(.sy-stack) > .sy-ph {
  margin-bottom: 4px;
}
.sy-ph--narrow {
  max-width: 880px;
  margin-inline: auto;
}
.sy-ph-row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-start;
  gap: 12px 16px;
}
.sy-ph-text {
  flex: 1 1 240px;
  min-width: 0;
}
/* phones: the sub line wraps beside the primary button instead of leaving it alone on a row */
@media (max-width: 767px) {
  .sy-ph-text { flex-basis: 160px; }
}
.sy-ph-title-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}
.sy-ph-title {
  margin: 0;
  color: var(--sy-fg);
  overflow-wrap: anywhere;
}
.sy-ph-back {
  display: inline-grid;
  place-items: center;
  width: 32px;
  height: 32px;
  margin-inline-start: -6px;
  border-radius: var(--sy-radius-md);
  color: var(--sy-muted);
  transition: background-color .15s ease-out;
}
.sy-ph-back:hover {
  background: var(--sy-sunken);
  color: var(--sy-fg);
}
.sy-ph-sub {
  margin: 2px 0 0;
  color: var(--sy-muted);
}
.sy-ph-actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  margin-inline-start: auto;
}
.sy-ph-more {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  gap: 8px;
  min-width: 160px;
}
.sy-ph-tabs {
  margin-top: 16px;
}
</style>
