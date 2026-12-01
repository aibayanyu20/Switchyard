<script setup lang="ts">
import type { ConfigGraphResponse, GraphRule } from '@/api/types'
import { CloseCircleOutlined, ExclamationCircleOutlined, InfoCircleOutlined } from '@antdv-next/icons'
import { computed, nextTick, ref, watch } from 'vue'
import { dnsChip, EXIT_KIND_LABEL, findingsOfRule, GRAPH_LAYER_TAG, groupRulesByExit, HEALTH_LABEL, maxSeverity, SEVERITY_LABEL } from '@/utils/configGraph'

/** v0.19 规则走向 on phones (and for screen readers): rules grouped by the exit they use. */
const props = defineProps<{ data: ConfigGraphResponse, rule: number | null }>()
const emit = defineEmits<{ selectRule: [n: number | null] }>()

const groups = computed(() => groupRulesByExit(props.data))
const ICON = { danger: CloseCircleOutlined, warn: ExclamationCircleOutlined, info: InfoCircleOutlined }

// a rule selected from 风险检查 / a ?rule= link may be below the fold
const root = ref<HTMLElement | null>(null)
watch(() => [props.rule, props.data] as const, async ([n]) => {
  if (n === null)
    return
  await nextTick()
  const el = root.value?.querySelector(`[data-n="${n}"]`)
  if (el && typeof el.scrollIntoView === 'function')
    el.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}, { immediate: true })
function severity(r: GraphRule) {
  return maxSeverity(findingsOfRule(props.data, r))
}
function label(r: GraphRule) {
  return r.layer === 'default' || r.layer === 'final' ? '其余流量' : (r.summary || `第 ${r.n} 条`)
}
</script>

<template>
  <div ref="root" class="grid gap-3 min-w-0">
    <section v-for="g in groups" :key="g.ref" class="cg-group" :aria-label="`走「${g.exit.label}」的规则`">
      <header class="cg-ghead">
        <span class="cg-bar" :class="g.exit.kind === 'direct' ? 'tone-direct' : g.exit.kind === 'block' ? 'tone-block' : 'tone-proxy'" aria-hidden="true" />
        <div class="min-w-0">
          <div class="sy-row flex-wrap gap-1.5">
            <span class="text-body-sm font-600 sy-break">{{ g.exit.label }}</span>
            <span v-if="EXIT_KIND_LABEL[g.exit.kind] !== g.exit.label" class="sy-chip">{{ EXIT_KIND_LABEL[g.exit.kind] }}</span>
            <span v-if="g.exit.health !== 'ok' && HEALTH_LABEL[g.exit.health]" class="sy-chip" :class="g.exit.health === 'disabled' ? '' : 'sy-chip-bad'">{{ HEALTH_LABEL[g.exit.health] }}</span>
          </div>
          <div class="text-caption color-ant-text-tertiary sy-break">
            {{ g.route }}
          </div>
        </div>
      </header>
      <ul class="cg-rules">
        <li v-for="r in g.rules" :key="r.n" :data-n="r.n">
          <button
            type="button"
            class="cg-row"
            :class="{ 'is-active': rule === r.n, 'is-dead': r.dead }"
            :aria-pressed="rule === r.n"
            @click="emit('selectRule', rule === r.n ? null : r.n)"
          >
            <component :is="ICON[severity(r)!]" v-if="severity(r)" class="sev" :class="`sev-${severity(r)}`" aria-hidden="true" />
            <span v-else class="sev" aria-hidden="true" />
            <span class="mono text-caption color-ant-text-tertiary">{{ r.n }}</span>
            <span class="text-caption color-ant-text-tertiary">{{ GRAPH_LAYER_TAG[r.layer] }}</span>
            <span class="cg-text text-body-sm sy-break">{{ label(r) }}<template v-if="r.dead">（不会生效）</template></span>
            <span v-if="severity(r)" class="sr-only">有{{ SEVERITY_LABEL[severity(r)!] }}问题</span>
            <span v-if="r.dns" class="cg-chip text-caption" :class="{ 'is-leak': r.dns.leak }" :title="dnsChip(r.dns)!.title">{{ dnsChip(r.dns)!.text }}</span>
          </button>
        </li>
      </ul>
    </section>
  </div>
</template>

<style scoped>
.cg-group { border: 1px solid var(--sy-line); border-radius: var(--sy-radius-md); overflow: hidden; }
.cg-ghead { display: flex; gap: 10px; padding: 10px 12px; background: var(--sy-sunken); }
.cg-bar { width: 4px; border-radius: 2px; flex: none; }
.cg-bar.tone-proxy { background: var(--sy-accent); }
.cg-bar.tone-direct { background: var(--sy-ok); }
.cg-bar.tone-block { background: var(--sy-bad); }
.cg-rules { list-style: none; margin: 0; padding: 0; }
.cg-rules li + li { border-top: 1px solid var(--sy-line); }
.cg-row {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 44px;
  padding: 8px 12px;
  background: none;
  border: 0;
  text-align: left;
  color: inherit;
  cursor: pointer;
}
.cg-row:hover { background: var(--sy-sunken); }
.cg-row.is-active { background: var(--sy-accent-soft); }
.cg-row.is-dead .cg-text { color: var(--sy-faint); text-decoration: line-through; }
.cg-text { flex: 1; min-width: 0; }
.sev { width: 14px; flex: none; font-size: 14px; display: inline-flex; }
.sev.sev-danger { color: var(--sy-bad); }
.sev.sev-warn { color: var(--sy-warn); }
.sev.sev-info { color: var(--sy-faint); }
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip: rect(0, 0, 0, 0);
  white-space: nowrap;
  border: 0;
}
.cg-chip {
  flex: none;
  padding: 0 8px;
  border-radius: 10px;
  line-height: 18px;
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  color: var(--sy-muted);
}
.cg-chip.is-leak { background: var(--sy-warn-soft); border-color: var(--sy-warn); color: var(--sy-warn); }
</style>
