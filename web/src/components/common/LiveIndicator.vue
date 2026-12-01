<script setup lang="ts">
import { storeToRefs } from 'pinia'
import { computed } from 'vue'
import { useLiveStore } from '@/stores/live'
import { liveIndicatorView } from '@/utils/live'

/**
 * v0.16: how live numbers reach this page, shown once (sidebar footer / mobile top bar /
 * 控制台 title): 实时 (pushed over WebSocket) · 连接中… (first handshake) · 重连中… (a working
 * socket dropped) · 轮询 (WebSocket unavailable, the page refreshes on a timer) · 连不上 (the
 * timed refreshes fail). Nothing while no page uses live data.
 */
const props = withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })
const live = useLiveStore()
const { mode, everConnected, httpFailing } = storeToRefs(live)

const view = computed(() => liveIndicatorView(mode.value, everConnected.value, httpFailing.value))
</script>

<template>
  <a-tooltip v-if="view" :title="view.tip">
    <span class="sy-li" :class="[`sy-tone-${view.tone}`, { 'sy-li--compact': props.compact }]" tabindex="0" :aria-label="`${view.label}：${view.tip}`">
      <span class="sy-li-dot" :class="{ 'sy-li-pulse': view.tone === 'ok' }" aria-hidden="true" />
      <span v-if="!props.compact" class="sy-li-label">{{ view.label }}</span>
    </span>
  </a-tooltip>
</template>

<style scoped>
.sy-li {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 2px 8px;
  border-radius: 999px;
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  white-space: nowrap;
  cursor: default;
}
.sy-tone-neutral.sy-li { color: var(--sy-muted); }
.sy-li--compact {
  padding: 4px;
  background: transparent;
}
.sy-li-dot {
  position: relative;
  width: 7px;
  height: 7px;
  border-radius: 999px;
  background: var(--tone);
}
.sy-li-pulse::after {
  content: '';
  position: absolute;
  inset: -3px;
  border-radius: 999px;
  border: 1px solid var(--tone);
  opacity: 0;
  animation: sy-li-ping 2.4s ease-out infinite;
}
@keyframes sy-li-ping {
  0% { transform: scale(.6); opacity: .7; }
  80%, 100% { transform: scale(1.6); opacity: 0; }
}
@media (prefers-reduced-motion: reduce) {
  .sy-li-pulse::after { animation: none; }
}
</style>
