<script setup lang="ts">
import { CheckOutlined } from '@antdv-next/icons'
import { computed, nextTick, useTemplateRef, watch } from 'vue'
import ResponsiveDialog from './ResponsiveDialog.vue'

/**
 * Multi-step dialog: compact horizontal steps (numbered circle, done = check, label beside it
 * from 640px, dots on phones), scrolling body (default slot) and a sticky footer slot.
 * Step icons are drawn from state only (no icon transition).
 */
const props = withDefaults(defineProps<{
  steps: { key: string, title: string }[]
  /** 0-based index of the current step */
  current: number
  title: string
  width?: number
  beforeClose?: () => boolean | Promise<boolean>
}>(), { width: 720 })

/** labels no longer fit beside every step: only the current one keeps its label (plus 第 n/N 步) */
const compact = computed(() => props.steps.length > 5)
const open = defineModel<boolean>('open', { required: true })

const currentTitle = computed(() => props.steps[props.current]?.title ?? '')

// every step starts at its top (the body, or the drawer on phones, keeps the old offset otherwise)
const body = useTemplateRef<HTMLElement>('body')
watch(() => props.current, async () => {
  await nextTick()
  const el = body.value
  if (!el)
    return
  el.scrollTop = 0
  const outer = el.closest<HTMLElement>('.ant-drawer-body, .ant-modal-body, .ant-modal-wrap')
  if (outer)
    outer.scrollTop = 0
})
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="width" :before-close="beforeClose" top>
    <nav v-if="steps.length > 1" class="sy-wz-steps" :class="{ 'sy-wz-steps--compact': compact }" aria-label="步骤">
      <ol class="sy-wz-list">
        <li
          v-for="(s, i) in steps"
          :key="s.key"
          class="sy-wz-step"
          :class="{ 'sy-wz-step--done': i < current, 'sy-wz-step--cur': i === current }"
          :aria-current="i === current ? 'step' : undefined"
        >
          <span class="sy-wz-dot">
            <CheckOutlined v-if="i < current" aria-hidden="true" />
            <span v-else>{{ i + 1 }}</span>
          </span>
          <span class="sy-wz-label" :class="{ 'sr-only': compact && i !== current }">{{ s.title }}</span>
          <span v-if="i < steps.length - 1" class="sy-wz-bar" aria-hidden="true" />
        </li>
      </ol>
      <div class="sy-wz-mobile-title text-body-sm">
        第 {{ current + 1 }}/{{ steps.length }} 步 · {{ currentTitle }}
      </div>
    </nav>
    <div ref="body" class="sy-wz-body">
      <slot />
    </div>
    <template v-if="$slots.footer" #footer>
      <slot name="footer" />
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-wz-steps {
  margin: 0 0 20px;
}
.sy-wz-list {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
  max-height: 48px;
}
.sy-wz-step {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1 1 0;
  min-width: 0;
  color: var(--sy-faint);
}
.sy-wz-step:last-child {
  flex: 0 1 auto;
}
.sy-wz-dot {
  flex: none;
  display: grid;
  place-items: center;
  width: 24px;
  height: 24px;
  border-radius: 999px;
  border: 1.5px solid var(--sy-line-strong);
  background: var(--sy-surface);
  font-size: 12px;
  font-weight: 600;
  color: var(--sy-muted);
}
.sy-wz-step--cur .sy-wz-dot {
  border-color: var(--sy-accent);
  background: var(--sy-accent);
  color: var(--sy-on-accent);
}
.sy-wz-step--done .sy-wz-dot {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
}
.sy-wz-label {
  font-size: 13px;
  line-height: 20px;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-wz-step--cur .sy-wz-label {
  color: var(--sy-fg);
  font-weight: 600;
}
.sy-wz-step--done .sy-wz-label {
  color: var(--sy-muted);
}
.sy-wz-bar {
  flex: 1 1 16px;
  min-width: 12px;
  height: 1.5px;
  background: var(--sy-line);
}
.sy-wz-step--done .sy-wz-bar {
  background: var(--sy-accent);
}
/* compact: the current step's label is shown whole, the others are dots */
.sy-wz-steps--compact .sy-wz-step--cur {
  flex: 0 0 auto;
}
.sy-wz-steps--compact .sy-wz-step--cur .sy-wz-label {
  overflow: visible;
}
.sy-wz-mobile-title {
  display: none;
  margin-top: 8px;
  color: var(--sy-muted);
}
@media (max-width: 639px) {
  .sy-wz-label { display: none; }
  .sy-wz-dot { width: 20px; height: 20px; font-size: 11px; }
  .sy-wz-mobile-title { display: block; }
}
.sy-wz-body {
  min-width: 0;
  max-height: min(64vh, 680px);
  overflow-y: auto;
  overscroll-behavior: contain;
  /* room for the (overlay) scrollbar so right-hand inputs are not covered */
  margin-inline: -4px -12px;
  padding-inline: 4px 12px;
}
@media (max-width: 767px) {
  .sy-wz-body { max-height: none; overflow: visible; margin-inline: -4px; padding-inline: 4px; }
}
</style>
