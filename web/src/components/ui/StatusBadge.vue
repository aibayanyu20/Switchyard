<script setup lang="ts">
import type { Tone } from '@/utils/status'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, InfoCircleFilled, LoadingOutlined, MinusCircleOutlined } from '@antdv-next/icons'
import { computed } from 'vue'

/** One status vocabulary everywhere: tag (soft pill with icon) or dot (coloured dot + text). */
const props = withDefaults(defineProps<{
  tone: Tone
  label: string
  variant?: 'dot' | 'tag'
  /** pulsing dot (live / busy) */
  pulse?: boolean
}>(), { variant: 'tag', pulse: false })

const icon = computed(() => ({
  ok: CheckCircleFilled,
  warn: ExclamationCircleFilled,
  bad: CloseCircleFilled,
  neutral: MinusCircleOutlined,
  info: InfoCircleFilled,
  busy: LoadingOutlined,
})[props.tone])
</script>

<template>
  <span class="sy-sb" :class="[`sy-tone-${tone}`, `sy-sb--${variant}`]" role="status">
    <template v-if="variant === 'dot'">
      <span class="sy-sb-dot" :class="{ 'sy-sb-pulse': pulse || tone === 'busy' }" aria-hidden="true" />
    </template>
    <component :is="icon" v-else class="sy-sb-icon" aria-hidden="true" />
    <span class="sy-sb-label">{{ label }}</span>
  </span>
</template>

<style scoped>
.sy-sb {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
  white-space: nowrap;
  vertical-align: middle;
}
.sy-sb--tag {
  padding: 2px 8px;
  border-radius: var(--sy-radius-sm);
  background: var(--tone-soft);
  color: var(--tone);
}
.sy-tone-neutral.sy-sb--tag {
  color: var(--sy-muted);
}
.sy-sb--dot {
  color: var(--sy-muted);
  font-weight: 400;
  font-size: 13px;
  line-height: 20px;
}
.sy-sb-label {
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-sb-icon {
  font-size: 12px;
}
.sy-sb-dot {
  position: relative;
  flex: none;
  width: 8px;
  height: 8px;
  border-radius: 999px;
  background: var(--tone);
}
.sy-sb-pulse::after {
  content: '';
  position: absolute;
  inset: -3px;
  border-radius: 999px;
  border: 2px solid var(--tone);
  opacity: 0;
  animation: sy-pulse 1.8s ease-out infinite;
}
@keyframes sy-pulse {
  0% { transform: scale(.6); opacity: .6; }
  100% { transform: scale(1.4); opacity: 0; }
}
</style>
