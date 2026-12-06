<script setup lang="ts">
import type { ConfigGraphResponse } from '@/api/types'
import type { CgFocus } from '@/utils/configGraph'
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import GraphCanvas from '@/components/graph/GraphCanvas.vue'
import { layoutConfigGraph } from '@/utils/configGraph'
import { exitNodeId, ruleFlowScene, ruleNodeId } from '@/utils/graphScenes'

/**
 * v0.19 规则走向 (desktop): 规则（按顺序） → 出口 → 线路, drawn with AntV X6 (GraphCanvas).
 * Hover (or keyboard focus) previews a path; click selects (the parent keeps it in the URL and opens the detail).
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
const scene = computed(() => ruleFlowScene(layout.value))

/** node id → what it stands for */
const targets = computed(() => {
  const m = new Map<string, CgFocus>()
  for (const b of layout.value.rules)
    m.set(ruleNodeId(b.n), { rule: b.n })
  for (const b of layout.value.exits)
    m.set(exitNodeId(b.ref), { exit: b.ref })
  return m
})

function activate(id: string) {
  const t = targets.value.get(id)
  if (t && 'rule' in t)
    emit('selectRule', props.rule === t.rule ? null : t.rule)
  else if (t && 'exit' in t)
    emit('selectExit', props.exit === t.exit ? null : t.exit)
}
function preview(id: string | null) {
  hover.value = id ? targets.value.get(id) ?? null : null
}
function clear() {
  if (props.rule !== null || props.exit) {
    emit('selectRule', null)
    emit('selectExit', null)
  }
}

// a rule selected from 风险检查 / a ?rule= link may be out of view: pan it in
// (a click on a box that is already visible does not move the view)
const canvas = ref<InstanceType<typeof GraphCanvas> | null>(null)
function revealRule() {
  if (props.rule !== null)
    canvas.value?.reveal(ruleNodeId(props.rule))
}
onMounted(revealRule)
watch(() => [props.rule, props.data] as const, async () => {
  await nextTick()
  revealRule()
})
</script>

<template>
  <GraphCanvas
    ref="canvas"
    class="cg-graph"
    :scene="scene"
    label="规则走向图"
    :min-height="280"
    :max-vh="0.75"
    @activate="activate"
    @hover="preview"
    @focus-node="preview"
    @blank="clear"
    @escape="clear"
  />
</template>

<style scoped>
/* X6 renders the cells outside this component's template: every rule is :deep */
:deep(.cg-head) { fill: var(--sy-muted); font-size: 12px; font-weight: 500; }

:deep(.cg-edge) {
  fill: none;
  stroke-width: 1.5;
  stroke-linecap: round;
  opacity: 0.75;
  transition: opacity 0.15s;
}
:deep(.cg-edge.tone-proxy) { stroke: var(--sy-accent); }
:deep(.cg-edge.tone-direct) { stroke: var(--sy-ok); }
:deep(.cg-edge.tone-block) { stroke: var(--sy-bad); }
:deep(.cg-edge.tone-backup) { stroke: var(--sy-accent); stroke-dasharray: 5 4; }
:deep(.cg-edge.tone-dead) { stroke: var(--sy-faint); stroke-dasharray: 3 4; }
:deep(.cg-edge.is-dim) { opacity: 0.12; }
:deep(.cg-edge.is-hot) { opacity: 1; stroke-width: 2.5; }

:deep(.cg-box) { transition: opacity 0.15s; }
:deep(.cg-box.is-dim) { opacity: 0.3; }
:deep(.cg-box:focus-visible .cg-rect) { stroke: var(--sy-accent); stroke-width: 2; }
:deep(.cg-rect) { fill: var(--sy-surface); stroke: var(--sy-line); stroke-width: 1; }
:deep(.cg-rule:hover .cg-rect),
:deep(.cg-exit:hover .cg-rect) { stroke: var(--sy-muted); }
:deep(.cg-box.is-active .cg-rect),
:deep(.cg-box.is-active:hover .cg-rect) { stroke: var(--sy-fg); stroke-width: 2; }

:deep(.cg-label) { fill: var(--sy-fg); font-size: 13px; font-weight: 500; }
:deep(.cg-sub) { fill: var(--sy-muted); font-size: 11px; }
:deep(.cg-n) { fill: var(--sy-muted); font-size: 11px; font-family: var(--sy-font-mono); }
:deep(.cg-tag) { fill: var(--sy-muted); font-size: 11px; }

/* dead rules: never reached */
:deep(.cg-rule.is-dead .cg-rect) { fill: var(--sy-sunken); stroke: var(--sy-faint); stroke-dasharray: 4 3; }
:deep(.cg-rule.is-dead .cg-label) { fill: var(--sy-faint); text-decoration: line-through; }

:deep(.cg-sev.sev-danger circle) { fill: var(--sy-bad); }
:deep(.cg-sev.sev-warn circle) { fill: var(--sy-warn); }
:deep(.cg-sev.sev-info circle) { fill: var(--sy-faint); }
:deep(.cg-sev text) { fill: var(--sy-surface); font-size: 9px; font-weight: 700; }

:deep(.cg-dns rect) { fill: var(--sy-sunken); stroke: var(--sy-line); }
:deep(.cg-dns text) { fill: var(--sy-muted); font-size: 11px; }
:deep(.cg-dns.is-leak rect) { fill: var(--sy-warn-soft); stroke: var(--sy-warn); }
:deep(.cg-dns.is-leak text) { fill: var(--sy-warn); font-weight: 500; }

/* exits / lines: fill by where the traffic ends up (three categories, no hue cycling) */
:deep(.cg-box.tone-proxy .cg-rect) { fill: var(--sy-accent-soft); }
:deep(.cg-box.tone-direct .cg-rect) { fill: var(--sy-ok-soft); }
:deep(.cg-box.tone-block .cg-rect) { fill: var(--sy-bad-soft); }
:deep(.cg-box.tone-block .cg-label) { fill: var(--sy-bad); }
:deep(.cg-exit.health-down .cg-rect),
:deep(.cg-exit.health-removed .cg-rect) { stroke: var(--sy-bad); stroke-dasharray: 4 3; }
:deep(.cg-exit.health-down .cg-sub),
:deep(.cg-exit.health-removed .cg-sub) { fill: var(--sy-bad); }
:deep(.cg-exit.health-disabled .cg-rect) { fill: var(--sy-surface); stroke: var(--sy-faint); stroke-dasharray: 4 3; }
:deep(.cg-line.is-more .cg-rect) { fill: var(--sy-sunken); stroke-dasharray: 4 3; }
:deep(.cg-line.is-more .cg-label) { fill: var(--sy-muted); }
</style>
