<script setup lang="ts">
import { RightOutlined, SafetyCertificateOutlined } from '@antdv-next/icons'
import { computed, onMounted } from 'vue'
import { RouterLink } from 'vue-router'
import { useConfigCheckStore } from '@/stores/configCheck'
import { overviewText } from '@/utils/configCheck'

/**
 * v0.19 控制台: 「配置体检：N 个需要注意」 linking to 配置拓扑 → 风险检查.
 * Hidden while nothing is danger / warn (提示 never nags) or the check failed.
 */
const store = useConfigCheckStore()
onMounted(() => void store.ensure())
const text = computed(() => (store.data ? overviewText(store.summary) : null))
</script>

<template>
  <RouterLink v-if="text" :to="{ name: 'topology', query: { tab: 'risk' } }" class="sy-cc" :class="`sy-tone-${text.tone}`">
    <span class="sy-cc-icon" aria-hidden="true"><SafetyCertificateOutlined /></span>
    <span class="min-w-0 flex-1">
      <span class="block text-body font-600">{{ text.title }}</span>
      <span class="block text-body-sm text-sy-muted sy-break">{{ text.detail }}</span>
    </span>
    <RightOutlined class="text-sy-faint" />
  </RouterLink>
</template>

<style scoped>
.sy-cc {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid color-mix(in srgb, var(--tone) 55%, var(--sy-line));
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  text-decoration: none;
}
.sy-cc:hover { box-shadow: var(--sy-e1); }
@media (prefers-color-scheme: dark) {
  :root:not([data-theme='light']) .sy-cc { border-color: color-mix(in srgb, var(--tone) 35%, transparent); }
}
:root[data-theme='dark'] .sy-cc { border-color: color-mix(in srgb, var(--tone) 35%, transparent); }
.sy-cc-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  border-radius: var(--sy-radius-lg);
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 18px;
}
</style>
