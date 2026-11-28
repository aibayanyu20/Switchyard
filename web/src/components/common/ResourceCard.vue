<script setup lang="ts">
import type { CardStatus } from '@/utils/cards'

/**
 * Card shell for list items: colored status stripe, selection checkbox, title,
 * status pill, mono subtitle with right-aligned meta, then tags / tinted panel /
 * footer action slots.
 */
withDefaults(defineProps<{
  title: string
  status: CardStatus
  pill?: string
  subtitle?: string
  metaRight?: string
  /** tooltip for metaRight (e.g. the absolute time) */
  metaTitle?: string
  selectable?: boolean
  /** dims the card (disabled items) */
  muted?: boolean
}>(), { selectable: true })

const selected = defineModel<boolean>('selected', { default: false })
</script>

<template>
  <article class="sy-rc" :class="[`sy-rc-${status}`, { 'sy-rc-selected': selected, 'sy-rc-muted': muted }]">
    <header class="sy-rc-head">
      <a-checkbox v-if="selectable" :checked="selected" :aria-label="`选择 ${title}`" @change="(e: any) => (selected = !!e.target.checked)" />
      <div class="sy-rc-title" :title="title">
        <slot name="title">
          {{ title }}
        </slot>
      </div>
      <span v-if="pill" class="sy-rc-pill">{{ pill }}</span>
    </header>
    <div v-if="subtitle || metaRight" class="sy-rc-sub">
      <span class="mono truncate" :title="subtitle">{{ subtitle }}</span>
      <span v-if="metaRight" class="sy-rc-meta" :title="metaTitle">{{ metaRight }}</span>
    </div>
    <div v-if="$slots.tags" class="sy-rc-tags">
      <slot name="tags" />
    </div>
    <div v-if="$slots.panel" class="sy-rc-panel">
      <slot name="panel" />
    </div>
    <footer v-if="$slots.footer" class="sy-rc-foot">
      <slot name="footer" />
    </footer>
  </article>
</template>

<style scoped>
.sy-rc {
  --rc-tone: var(--sy-faint);
  --rc-tone-soft: var(--sy-sunken);
  position: relative;
  display: flex;
  flex-direction: column;
  gap: 10px;
  min-width: 0;
  padding: 14px 16px 10px 20px;
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  border-radius: 12px;
  overflow: hidden;
  transition: border-color 0.15s, box-shadow 0.15s;
}
.sy-rc::before {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: 4px;
  background: var(--rc-tone);
}
.sy-rc:hover {
  box-shadow: 0 2px 10px rgb(0 0 0 / 0.06);
}
.sy-rc-selected {
  border-color: var(--sy-accent);
  box-shadow: 0 0 0 1px var(--sy-accent) inset;
}
.sy-rc-ok { --rc-tone: var(--sy-ok); --rc-tone-soft: var(--sy-ok-soft); }
.sy-rc-warn { --rc-tone: var(--sy-warn); --rc-tone-soft: var(--sy-warn-soft); }
.sy-rc-bad { --rc-tone: var(--sy-bad); --rc-tone-soft: var(--sy-bad-soft); }
.sy-rc-off { --rc-tone: var(--sy-line); --rc-tone-soft: var(--sy-sunken); }
.sy-rc-off .sy-rc-pill { color: var(--sy-muted); }

.sy-rc-head {
  display: flex;
  align-items: center;
  gap: 10px;
  min-width: 0;
}
.sy-rc-title {
  flex: 1;
  min-width: 0;
  font-size: 15px;
  font-weight: 600;
  color: var(--sy-fg);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-rc-muted .sy-rc-title {
  color: var(--sy-muted);
}
.sy-rc-pill {
  flex: none;
  padding: 0 8px;
  border-radius: 6px;
  font-size: 12px;
  line-height: 22px;
  font-weight: 500;
  background: var(--rc-tone-soft);
  color: var(--rc-tone);
}
.sy-rc-sub {
  display: flex;
  align-items: baseline;
  gap: 12px;
  min-width: 0;
  margin-top: -4px;
  color: var(--sy-muted);
}
.sy-rc-sub > .mono {
  flex: 1;
  min-width: 0;
}
.sy-rc-meta {
  flex: none;
  font-size: 12px;
  color: var(--sy-faint);
  font-variant-numeric: tabular-nums;
}
.sy-rc-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  min-width: 0;
}
.sy-rc-panel {
  display: flex;
  flex-direction: column;
  min-width: 0;
  padding: 10px 12px;
  background: var(--sy-sunken);
  border-radius: 8px;
}
.sy-rc-panel > :deep(* + *) {
  margin-top: 8px;
  padding-top: 8px;
  border-top: 1px dashed var(--sy-line);
}
.sy-rc-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: flex-end;
  gap: 2px 14px;
  margin-top: auto;
  padding-top: 8px;
  border-top: 1px solid var(--sy-line);
  font-size: 13px;
}
</style>
