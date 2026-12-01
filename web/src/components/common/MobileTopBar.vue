<script setup lang="ts">
import { ArrowLeftOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink, useRoute } from 'vue-router'
import { useUiStore } from '@/stores/ui'
import AccountMenu from './AccountMenu.vue'
import HealthPill from './HealthPill.vue'
import LiveIndicator from './LiveIndicator.vue'

/** Phone header (52px): back arrow (detail pages) · page title · live state · health dot · account avatar. */
const route = useRoute()
const ui = useUiStore()
const title = computed(() => ui.pageTitle || route.meta.title || 'Switchyard')
const back = computed(() => ui.pageBack ?? (route.name === 'device' ? { name: 'devices' } : null))
</script>

<template>
  <header class="sy-mt">
    <RouterLink v-if="back" :to="back" class="sy-mt-back" aria-label="返回">
      <ArrowLeftOutlined />
    </RouterLink>
    <h1 class="sy-mt-title">
      {{ title }}
    </h1>
    <LiveIndicator compact />
    <HealthPill compact />
    <AccountMenu compact placement="bottomRight" />
  </header>
</template>

<style scoped>
.sy-mt {
  position: sticky;
  top: 0;
  z-index: 100;
  display: flex;
  align-items: center;
  gap: 8px;
  height: var(--sy-topbar-h);
  padding: 0 8px 0 16px;
  padding-top: env(safe-area-inset-top);
  box-sizing: content-box;
  background: var(--sy-surface);
  border-bottom: 1px solid var(--sy-line);
}
.sy-mt-back {
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  margin-inline-start: -10px;
  border-radius: var(--sy-radius-md);
  color: var(--sy-fg);
  font-size: 16px;
}
.sy-mt-title {
  flex: 1;
  min-width: 0;
  margin: 0;
  font-size: 17px;
  line-height: 24px;
  font-weight: 600;
  color: var(--sy-fg);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
