<script setup lang="ts">
import type { Component } from 'vue'
import type { Tone } from '@/utils/status'

/**
 * Empty list / first-run state: 40px glyph in a 72px soft circle, title, one line, one primary action.
 * Optional (v0.16): `framed` draws the standard surface panel (border + radius) around it, for
 * pages where the state replaces the whole list; `compact` uses less padding and a 56px glyph
 * (inside cards, drawers).
 */
withDefaults(defineProps<{
  icon: Component
  tone?: Tone
  title: string
  description?: string
  framed?: boolean
  compact?: boolean
}>(), { tone: 'info', framed: false, compact: false })
</script>

<template>
  <div class="sy-empty" :class="[`sy-tone-${tone}`, { 'sy-empty--framed': framed, 'sy-empty--compact': compact }]">
    <div class="sy-empty-glyph" aria-hidden="true">
      <component :is="icon" />
    </div>
    <div class="text-title sy-empty-title">
      {{ title }}
    </div>
    <p v-if="description" class="text-body sy-empty-desc">
      {{ description }}
    </p>
    <div v-if="$slots.action || $slots.secondary" class="sy-empty-actions">
      <slot name="action" />
      <slot name="secondary" />
    </div>
  </div>
</template>

<style scoped>
.sy-empty {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  padding: 48px 16px;
}
.sy-empty--framed {
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
}
.sy-empty--compact {
  padding: 24px 16px;
}
.sy-empty--compact .sy-empty-glyph {
  width: 56px;
  height: 56px;
  margin-bottom: 12px;
  font-size: 28px;
}
.sy-empty-glyph {
  display: grid;
  place-items: center;
  width: 72px;
  height: 72px;
  margin-bottom: 16px;
  border-radius: 999px;
  background: var(--tone-soft);
  color: var(--tone);
  font-size: 40px;
}
.sy-empty-title {
  color: var(--sy-fg);
}
.sy-empty-desc {
  max-width: 420px;
  margin: 4px 0 0;
  color: var(--sy-muted);
}
.sy-empty-actions {
  display: flex;
  flex-wrap: wrap;
  justify-content: center;
  align-items: center;
  gap: 8px 16px;
  margin-top: 20px;
}
</style>
