<script setup lang="ts">
import type { Rule } from '@/api/types'
import { computed, ref, watch } from 'vue'
import MonacoEditor from '@/components/common/MonacoEditor.vue'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { buildRulesSchema } from '@/utils/jsonSchemas'
import { parseRulesJson, rulesToJson } from '@/utils/layers'

/**
 * 高级：JSON — the rule list as editable JSON. Reads `rules` once on mount (the parent
 * re-keys it to reload); every valid edit is emitted as the new list, invalid text emits
 * the problems and null so the parent keeps the last valid list.
 */
const props = defineProps<{ rules: Rule[], nodeIds: ReadonlySet<number> }>()
const emit = defineEmits<{ change: [rules: Rule[] | null, problems: string[]] }>()

const text = ref(rulesToJson(props.rules))
const relaysStore = useRelaysStore()
void relaysStore.ensure()
// relay:<id> existence is only checked once the relay list is known
const relayIds = computed(() => (relaysStore.loaded ? new Set(relaysStore.relays.map(r => r.id)) : undefined))
const ruleSetsStore = useRuleSetsStore()
void ruleSetsStore.ensure()
// v0.9: rule-set names are only checked once the list is known
const ruleSetNames = computed(() => (ruleSetsStore.loaded ? ruleSetsStore.ruleSets.map(s => s.name) : undefined))
const parsed = computed(() => parseRulesJson(text.value, props.nodeIds, relayIds.value, ruleSetNames.value))

watch(text, () => {
  const p = parsed.value
  emit('change', p.problems.length ? null : p.rules, p.problems)
})

// editor help only (squiggles / hover / completion of node:<id>); `parsed` stays the source of truth
const nodesStore = useNodesStore()
const schema = computed(() => buildRulesSchema(nodesStore.nodes.filter(n => props.nodeIds.has(n.id)), relaysStore.relays))

/** Ctrl/Cmd+S: tidy the JSON when it is valid. */
function formatIfValid() {
  if (!parsed.value.problems.length)
    text.value = rulesToJson(parsed.value.rules)
}

const example = `[
  {
    "note": "Netflix 直连",
    "match": { "geosite": ["netflix"] },
    "outbound": "direct"
  },
  {
    "match": { "domainSuffix": ["openai.com"], "port": [443] },
    "outbound": "node:1",
    "enabled": false
  }
]`
</script>

<template>
  <div class="grid gap-2">
    <div class="text-caption color-ant-text-tertiary leading-5">
      一个规则数组，从上到下依次匹配。每条：<span class="mono">match</span>（domainSuffix / domain / ipCidr / port / sourceIpCidr / protocol … 输入时有提示；<span class="mono">invert</span> 取反，<span class="mono">logical</span> 组合条件）、<span class="mono">outbound</span>（<span class="mono">direct</span>、<span class="mono">block</span>、<span class="mono">drop</span> 静默拦截 或 <span class="mono">node:编号</span>）、可选 <span class="mono">note</span> 备注和 <span class="mono">enabled</span>（默认 true）。
      <a-popover title="示例" placement="bottom">
        <template #content>
          <pre class="mono text-caption m-0">{{ example }}</pre>
        </template>
        <a>看示例</a>
      </a-popover>
    </div>
    <MonacoEditor
      v-model="text"
      language="json"
      :schema="schema"
      :auto-height="{ minLines: 10, maxLines: 28 }"
      :invalid="parsed.problems.length > 0"
      aria-label="规则 JSON"
      @save="formatIfValid"
    />
    <div v-if="parsed.problems.length" class="grid gap-0.5" aria-live="polite">
      <div v-for="(p, i) in parsed.problems.slice(0, 20)" :key="i" class="text-caption color-ant-error">
        · {{ p }}
      </div>
      <div v-if="parsed.problems.length > 20" class="text-caption color-ant-error">
        · 还有 {{ parsed.problems.length - 20 }} 个问题
      </div>
    </div>
    <div v-else class="text-caption color-ant-success">
      格式正确，共 {{ parsed.rules.length }} 条规则。
      <span class="color-ant-text-tertiary">保存时服务器还会再检查一次（例如正则写法）。</span>
    </div>
  </div>
</template>
