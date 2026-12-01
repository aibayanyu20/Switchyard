<script setup lang="ts">
import type { ConfigGraphResponse } from '@/api/types'
import type { CgExitBox, CgFocus, CgRuleBox } from '@/utils/configGraph'
import { computed, nextTick, ref, watch } from 'vue'
import { layoutConfigGraph, SEVERITY_LABEL } from '@/utils/configGraph'

/**
 * v0.19 规则走向 (desktop): 规则（按顺序） → 出口 → 线路, hand-written SVG.
 * Hover previews a path; click selects (the parent keeps it in the URL and opens the detail).
 */
const props = defineProps<{
  data: ConfigGraphResponse
  /** selected rule position (?rule=) */
  rule: number | null
  /** selected exit ref */
  exit: string | null
}>()
const emit = defineEmits<{
  selectRule: [n: number | null]
  selectExit: [ref: string | null]
}>()

const hover = ref<CgFocus>(null)
const focus = computed<CgFocus>(() => hover.value ?? (props.rule !== null ? { rule: props.rule } : props.exit ? { exit: props.exit } : null))
const layout = computed(() => layoutConfigGraph(props.data, { focus: focus.value }))

function ruleAria(b: CgRuleBox): string {
  const parts = [b.title]
  if (b.dead)
    parts.push('不会生效')
  if (b.dns)
    parts.push(b.dns.title)
  if (b.severity)
    parts.push(`有${SEVERITY_LABEL[b.severity]}问题`)
  return parts.join('，')
}
function exitAria(b: CgExitBox): string {
  return b.title
}
function clickRule(n: number) {
  emit('selectRule', props.rule === n ? null : n)
}
function clickExit(ref: string) {
  emit('selectExit', props.exit === ref ? null : ref)
}
function onKey(e: KeyboardEvent) {
  if (e.key === 'Escape' && (props.rule !== null || props.exit)) {
    emit('selectRule', null)
    emit('selectExit', null)
  }
}
/** DNS chip geometry (right edge of the rule row) */
const CHIP_W = 72
/** severity glyph inside the dot, so it is not told by colour alone */
const SEV_GLYPH = { danger: '×', warn: '!', info: 'i' } as const

// a rule selected from 风险检查 / a ?rule= link may be below the fold: bring it into view
// ('nearest': a click on a row that is already visible does not jump)
const root = ref<HTMLElement | null>(null)
watch(() => [props.rule, props.data] as const, async ([n]) => {
  if (n === null)
    return
  await nextTick()
  const el = root.value?.querySelector(`[data-n="${n}"]`)
  if (el && typeof el.scrollIntoView === 'function')
    el.scrollIntoView({ block: 'nearest', inline: 'nearest', behavior: 'smooth' })
}, { immediate: true })
</script>

<template>
  <div ref="root" class="cg-scroll overflow-auto max-h-[60vh] xl:max-h-none" tabindex="-1" @keydown="onKey">
    <svg
      class="cg-svg block"
      :viewBox="`0 0 ${layout.width} ${layout.height}`"
      :width="layout.width"
      :style="{ maxWidth: '100%', minWidth: `${Math.round(layout.width * 0.78)}px` }"
      role="group"
      aria-label="规则走向图"
      @mouseleave="hover = null"
    >
      <text v-for="h in layout.heads" :key="h.text" class="cg-head" :x="h.x" y="28">{{ h.text }}</text>

      <g>
        <path
          v-for="e in layout.edges"
          :key="e.id"
          :d="e.d"
          class="cg-edge"
          :class="[`tone-${e.tone}`, { 'is-dim': e.dim, 'is-hot': e.hot }]"
        />
      </g>

      <!-- rules -->
      <g
        v-for="b in layout.rules"
        :key="b.id"
        class="cg-box cg-rule"
        :class="{ 'is-dim': b.dim, 'is-active': b.active, 'is-dead': b.dead }"
        :data-n="b.n"
        :transform="`translate(${b.x},${b.y})`"
        role="button"
        tabindex="0"
        :aria-pressed="b.active"
        :aria-label="ruleAria(b)"
        @mouseenter="hover = { rule: b.n }"
        @focus="hover = { rule: b.n }"
        @blur="hover = null"
        @click="clickRule(b.n)"
        @keydown.enter.prevent="clickRule(b.n)"
        @keydown.space.prevent="clickRule(b.n)"
      >
        <title>{{ ruleAria(b) }}</title>
        <rect class="cg-rect" :width="b.w" :height="b.h" rx="8" />
        <g v-if="b.severity" class="cg-sev" :class="`sev-${b.severity}`" aria-hidden="true">
          <circle cx="9" :cy="b.h / 2" r="6" />
          <text x="9" :y="b.h / 2 + 3" text-anchor="middle">{{ SEV_GLYPH[b.severity] }}</text>
        </g>
        <text class="cg-n" x="20" :y="b.h / 2 + 4">{{ b.n }}</text>
        <text class="cg-tag" x="42" :y="b.h / 2 + 4">{{ b.tag }}</text>
        <text class="cg-label" x="74" :y="b.h / 2 + 4.5">{{ b.label }}</text>
        <g v-if="b.dns" :transform="`translate(${b.w - CHIP_W - 6},${(b.h - 20) / 2})`" class="cg-dns" :class="{ 'is-leak': b.dns.leak }">
          <rect :width="CHIP_W" height="20" rx="10" />
          <text :x="CHIP_W / 2" y="14" text-anchor="middle">{{ b.dns.text }}</text>
        </g>
      </g>

      <!-- exits -->
      <g
        v-for="b in layout.exits"
        :key="b.id"
        class="cg-box cg-exit"
        :class="[`tone-${b.tone}`, `health-${b.health}`, { 'is-dim': b.dim, 'is-active': b.active }]"
        :transform="`translate(${b.x},${b.y})`"
        role="button"
        tabindex="0"
        :aria-pressed="b.active"
        :aria-label="exitAria(b)"
        @mouseenter="hover = { exit: b.ref }"
        @focus="hover = { exit: b.ref }"
        @blur="hover = null"
        @click="clickExit(b.ref)"
        @keydown.enter.prevent="clickExit(b.ref)"
        @keydown.space.prevent="clickExit(b.ref)"
      >
        <title>{{ exitAria(b) }}</title>
        <rect class="cg-rect" :width="b.w" :height="b.h" rx="8" />
        <text class="cg-label" x="12" :y="b.sub ? 18 : 27">{{ b.label }}</text>
        <text v-if="b.sub" class="cg-sub" x="12" y="34">{{ b.sub }}</text>
      </g>

      <!-- lines -->
      <g
        v-for="b in layout.lines"
        :key="b.id"
        class="cg-box cg-line"
        :class="[`tone-${b.tone}`, { 'is-dim': b.dim, 'is-more': b.more }]"
        :transform="`translate(${b.x},${b.y})`"
      >
        <title>{{ b.title }}</title>
        <rect class="cg-rect" :width="b.w" :height="b.h" rx="8" />
        <text class="cg-label" x="12" :y="b.sub ? 18 : 27">{{ b.label }}</text>
        <text v-if="b.sub" class="cg-sub" x="12" y="34">{{ b.sub }}</text>
      </g>
    </svg>
  </div>
</template>

<style scoped>
.cg-scroll { max-width: 100%; outline: none; }
.cg-svg { height: auto; }
.cg-head { fill: var(--sy-muted); font-size: 12px; font-weight: 500; }

.cg-edge {
  fill: none;
  stroke-width: 1.5;
  stroke-linecap: round;
  opacity: 0.75;
  transition: opacity 0.15s;
}
.cg-edge.tone-proxy { stroke: var(--sy-accent); }
.cg-edge.tone-direct { stroke: var(--sy-ok); }
.cg-edge.tone-block { stroke: var(--sy-bad); }
.cg-edge.tone-backup { stroke: var(--sy-accent); stroke-dasharray: 5 4; }
.cg-edge.tone-dead { stroke: var(--sy-faint); stroke-dasharray: 3 4; }
.cg-edge.is-dim { opacity: 0.12; }
.cg-edge.is-hot { opacity: 1; stroke-width: 2.5; }

.cg-box { transition: opacity 0.15s; }
.cg-box.is-dim { opacity: 0.3; }
.cg-rule, .cg-exit { cursor: pointer; }
.cg-box:focus { outline: none; }
.cg-box:focus-visible .cg-rect { stroke: var(--sy-accent); stroke-width: 2; }
.cg-rect { fill: var(--sy-surface); stroke: var(--sy-line); stroke-width: 1; }
.cg-rule:hover .cg-rect, .cg-exit:hover .cg-rect { stroke: var(--sy-muted); }
.cg-box.is-active .cg-rect, .cg-box.is-active:hover .cg-rect { stroke: var(--sy-fg); stroke-width: 2; }

.cg-label { fill: var(--sy-fg); font-size: 13px; font-weight: 500; }
.cg-sub { fill: var(--sy-muted); font-size: 11px; }
.cg-n { fill: var(--sy-muted); font-size: 11px; font-family: var(--sy-font-mono); }
.cg-tag { fill: var(--sy-muted); font-size: 11px; }

/* dead rules: never reached */
.cg-rule.is-dead .cg-rect { fill: var(--sy-sunken); stroke: var(--sy-faint); stroke-dasharray: 4 3; }
.cg-rule.is-dead .cg-label { fill: var(--sy-faint); text-decoration: line-through; }

.cg-sev.sev-danger circle { fill: var(--sy-bad); }
.cg-sev.sev-warn circle { fill: var(--sy-warn); }
.cg-sev.sev-info circle { fill: var(--sy-faint); }
.cg-sev text { fill: var(--sy-surface); font-size: 9px; font-weight: 700; }

.cg-dns rect { fill: var(--sy-sunken); stroke: var(--sy-line); }
.cg-dns text { fill: var(--sy-muted); font-size: 11px; }
.cg-dns.is-leak rect { fill: var(--sy-warn-soft); stroke: var(--sy-warn); }
.cg-dns.is-leak text { fill: var(--sy-warn); font-weight: 500; }

/* exits / lines: fill by where the traffic ends up (three categories, no hue cycling) */
.tone-proxy .cg-rect { fill: var(--sy-accent-soft); }
.tone-direct .cg-rect { fill: var(--sy-ok-soft); }
.tone-block .cg-rect { fill: var(--sy-bad-soft); }
.tone-block .cg-label { fill: var(--sy-bad); }
.cg-exit.health-down .cg-rect, .cg-exit.health-removed .cg-rect { stroke: var(--sy-bad); stroke-dasharray: 4 3; }
.cg-exit.health-down .cg-sub, .cg-exit.health-removed .cg-sub { fill: var(--sy-bad); }
.cg-exit.health-disabled .cg-rect { fill: var(--sy-surface); stroke: var(--sy-faint); stroke-dasharray: 4 3; }
.cg-line.is-more .cg-rect { fill: var(--sy-sunken); stroke-dasharray: 4 3; }
.cg-line.is-more .cg-label { fill: var(--sy-muted); }
</style>
