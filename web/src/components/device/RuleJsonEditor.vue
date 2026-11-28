<script setup lang="ts">
import type { Rule } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { parseRulesJson, rulesToJson } from '@/utils/layers'

/**
 * 高级：JSON — the rule list as editable JSON. Reads `rules` once on mount (the parent
 * re-keys it to reload); every valid edit is emitted as the new list, invalid text emits
 * the problems and null so the parent keeps the last valid list.
 */
const props = defineProps<{ rules: Rule[], nodeIds: ReadonlySet<number> }>()
const emit = defineEmits<{ change: [rules: Rule[] | null, problems: string[]] }>()

const text = ref(rulesToJson(props.rules))
const parsed = computed(() => parseRulesJson(text.value, props.nodeIds))

watch(text, () => {
  const p = parsed.value
  emit('change', p.problems.length ? null : p.rules, p.problems)
})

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
    <div class="text-[12px] color-ant-text-tertiary leading-5">
      一个规则数组，从上到下依次匹配。每条：<span class="mono">match</span>（domain / domainSuffix / domainKeyword / domainRegex / geosite / geoip / ipCidr / port / portRange / network）、<span class="mono">outbound</span>（<span class="mono">direct</span>、<span class="mono">block</span> 或 <span class="mono">node:编号</span>）、可选 <span class="mono">note</span> 备注和 <span class="mono">enabled</span>（默认 true）。
      <a-popover title="示例" placement="bottom">
        <template #content>
          <pre class="mono text-[12px] m-0">{{ example }}</pre>
        </template>
        <a>看示例</a>
      </a-popover>
    </div>
    <a-textarea
      v-model:value="text"
      :auto-size="{ minRows: 10, maxRows: 28 }"
      spellcheck="false"
      class="sy-json"
      aria-label="规则 JSON"
      :status="parsed.problems.length ? 'error' : undefined"
    />
    <div v-if="parsed.problems.length" class="grid gap-0.5" aria-live="polite">
      <div v-for="(p, i) in parsed.problems.slice(0, 20)" :key="i" class="text-[12px] color-ant-error">
        · {{ p }}
      </div>
      <div v-if="parsed.problems.length > 20" class="text-[12px] color-ant-error">
        · 还有 {{ parsed.problems.length - 20 }} 个问题
      </div>
    </div>
    <div v-else class="text-[12px] color-ant-success">
      格式正确，共 {{ parsed.rules.length }} 条规则。
      <span class="color-ant-text-tertiary">保存时服务器还会再检查一次（例如正则写法）。</span>
    </div>
  </div>
</template>

<style scoped>
.sy-json {
  font-family: var(--sy-font-mono);
  font-size: 12.5px;
  line-height: 1.55;
}
</style>
