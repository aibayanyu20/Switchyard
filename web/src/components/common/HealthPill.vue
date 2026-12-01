<script setup lang="ts">
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { useHealth } from '@/composables/useHealth'

/**
 * 「一切正常」/「有 {n} 个问题」/「代理服务没在运行」/「状态未知」 → 首页.
 * `compact` = just the dot on a transparent 32px target (rail, phone top bar).
 */
withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })
const { health } = useHealth()

const tone = computed(() => ({ ok: 'ok', warn: 'warn', bad: 'bad', unknown: 'neutral' } as const)[health.value.level])
const text = computed(() => {
  const h = health.value
  if (h.level === 'ok' || h.level === 'unknown')
    return h.title
  if (h.issues.some(i => i.id === 'singbox'))
    return '代理服务没在运行'
  return h.issues.length === 1 ? '有 1 个问题' : `有 ${h.issues.length} 个问题`
})
</script>

<template>
  <a-tooltip :title="compact ? text : undefined" placement="right">
    <RouterLink :to="{ name: 'overview' }" class="sy-hp" :class="[`sy-tone-${tone}`, { 'sy-hp--compact': compact }]" :aria-label="`状态：${text}`">
      <span class="sy-hp-dot" :class="{ 'sy-hp-dot--alert': tone === 'bad' }" aria-hidden="true" />
      <span v-if="!compact" class="sy-hp-text">{{ text }}</span>
    </RouterLink>
  </a-tooltip>
</template>

<style scoped>
.sy-hp {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 6px 10px;
  border-radius: var(--sy-radius-md);
  background: var(--tone-soft);
  color: var(--sy-fg);
  font-size: 13px;
  line-height: 20px;
  font-weight: 500;
  text-decoration: none;
  transition: filter .15s ease-out;
}
.sy-tone-neutral.sy-hp {
  background: var(--sy-sunken);
  color: var(--sy-muted);
}
.sy-hp:hover {
  filter: brightness(.97);
  color: var(--sy-fg);
}
.sy-hp--compact,
.sy-tone-neutral.sy-hp--compact {
  justify-content: center;
  width: 32px;
  height: 32px;
  padding: 0;
  background: transparent;
}
.sy-hp--compact:hover {
  filter: none;
  background: var(--sy-sunken);
}
.sy-hp-dot {
  position: relative;
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--tone);
}
.sy-hp-dot--alert::after {
  content: '';
  position: absolute;
  inset: -3px;
  border-radius: 999px;
  border: 2px solid var(--tone);
  animation: sy-hp-pulse 1.8s ease-out infinite;
}
@keyframes sy-hp-pulse {
  0% { transform: scale(.6); opacity: .7; }
  100% { transform: scale(1.5); opacity: 0; }
}
.sy-hp-text {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
</style>
