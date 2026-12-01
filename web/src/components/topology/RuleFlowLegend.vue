<script setup lang="ts">
import type { GraphDnsKind } from '@/api/types'
import { computed } from 'vue'
import { DNS_KIND_TEXT, DNS_LEAK_TEXT } from '@/utils/configGraph'

/** 规则走向 legend: line = where traffic ends up; DNS chip; severity dot. */
const props = defineProps<{
  /** the DNS chip kinds the current subject uses (omitted: all) */
  dnsKinds?: readonly GraphDnsKind[]
  /** whether some row has a DNS leak (omitted: show the leak chip) */
  leak?: boolean
}>()
const lines = [
  { cls: 'tone-proxy', text: '走代理' },
  { cls: 'tone-direct', text: '直连' },
  { cls: 'tone-block', text: '拦截' },
  { cls: 'tone-backup', text: '备用（出口不可用时）' },
  { cls: 'tone-dead', text: '不会生效' },
]
const dots = [
  { cls: 'sev-danger', glyph: '×', text: '危险' },
  { cls: 'sev-warn', glyph: '!', text: '警告' },
  { cls: 'sev-info', glyph: 'i', text: '提示' },
]
const DNS_GLOSS: Readonly<Record<GraphDnsKind, string>> = {
  remote: '经代理解析',
  direct: '本机解析（直连正常）',
  node: '经节点解析（旁路由）',
  client: '订阅用户的客户端解析（规则方案）',
}
const ORDER: readonly GraphDnsKind[] = ['remote', 'node', 'direct', 'client']
const chips = computed(() => ORDER
  .filter(k => !props.dnsKinds || props.dnsKinds.includes(k))
  .map(k => ({ kind: k, text: DNS_KIND_TEXT[k], gloss: DNS_GLOSS[k] })))
const showLeak = computed(() => props.leak ?? true)
</script>

<template>
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-caption color-ant-text-secondary">
    <span v-for="l in lines" :key="l.cls" class="inline-flex items-center gap-1.5">
      <svg width="26" height="8" aria-hidden="true"><line x1="1" y1="4" x2="25" y2="4" class="sw" :class="l.cls" /></svg>
      {{ l.text }}
    </span>
    <span v-for="c in chips" :key="c.kind" class="inline-flex items-center gap-1.5">
      <span class="cg-chip">{{ c.text }}</span>
      <span class="color-ant-text-tertiary">= {{ c.gloss }}</span>
    </span>
    <span v-if="showLeak" class="inline-flex items-center gap-1.5">
      <span class="cg-chip is-leak">{{ DNS_LEAK_TEXT }}</span>
      <span class="color-ant-text-tertiary">橙色 = 本该走代理的域名在本地解析，有泄露风险</span>
    </span>
    <span class="inline-flex items-center gap-2">
      <span v-for="d in dots" :key="d.cls" class="inline-flex items-center gap-1">
        <span class="dot" :class="d.cls" aria-hidden="true">{{ d.glyph }}</span>{{ d.text }}
      </span>
    </span>
  </div>
</template>

<style scoped>
.sw { stroke-width: 2.5; stroke-linecap: round; }
.sw.tone-proxy { stroke: var(--sy-accent); }
.sw.tone-direct { stroke: var(--sy-ok); }
.sw.tone-block { stroke: var(--sy-bad); }
.sw.tone-backup { stroke: var(--sy-accent); stroke-dasharray: 5 4; }
.sw.tone-dead { stroke: var(--sy-faint); stroke-dasharray: 3 4; }
.cg-chip {
  display: inline-block;
  padding: 0 8px;
  border-radius: 10px;
  line-height: 18px;
  background: var(--sy-sunken);
  border: 1px solid var(--sy-line);
  color: var(--sy-muted);
}
.cg-chip.is-leak { background: var(--sy-warn-soft); border-color: var(--sy-warn); color: var(--sy-warn); }
.dot {
  width: 12px;
  height: 12px;
  border-radius: 50%;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  font-size: 9px;
  font-weight: 700;
  line-height: 1;
  color: var(--sy-surface);
}
.dot.sev-danger { background: var(--sy-bad); }
.dot.sev-warn { background: var(--sy-warn); }
.dot.sev-info { background: var(--sy-faint); }
</style>
