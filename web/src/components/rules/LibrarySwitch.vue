<script setup lang="ts">
import type { LibraryChange, LibraryConvertResult, Rule } from '@/api/types'
import { computed, ref, shallowRef } from 'vue'
import { rulesApi } from '@/api'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { applyConversion, usesLegacySets } from '@/utils/ruleLibrary'

/**
 * v0.22: a list that still uses the old built-in sets (lib-*) gets a notice;
 * 「对比并切换」 shows which sites change their exit, then hands the new list
 * to the page as an unsaved change.
 */
const props = defineProps<{
  rules: Rule[]
  /** default exit of the list; '' = whatever comes after it */
  final: string
  /** exit name for the user */
  label: (target: string) => string
}>()
const emit = defineEmits<{ apply: [rules: Rule[]] }>()

const store = useRuleSetsStore()
const needed = computed(() => usesLegacySets(props.rules))

const open = ref(false)
const loading = ref(false)
const result = shallowRef<LibraryConvertResult | null>(null)
let source: Rule[] = []

async function compare() {
  loading.value = true
  try {
    source = [...props.rules]
    result.value = await rulesApi.libraryConvert(source.map(r => ({ enabled: r.enabled, match: r.match, target: r.outbound })), props.final)
    only.value = 'listed'
    if (!result.value.changes.some(c => c.listed))
      only.value = 'all'
    open.value = true
  }
  catch {
    // message already shown by the http client
  }
  finally {
    loading.value = false
  }
}

const only = ref<'listed' | 'all'>('listed')
const onlyOptions = computed(() => [
  { label: `旧规则里写过的（${result.value?.changes.filter(c => c.listed).length ?? 0}）`, value: 'listed' },
  { label: `全部（${result.value?.changed ?? 0}）`, value: 'all' },
])
const exitName = (t: string) => (t ? props.label(t) : '默认出口')
const catName = (c: LibraryChange) => (c.category === 'geoip-cn' ? '国内 IP' : c.category ? store.label(c.category) : '其他网站（没有命中规则）')

interface Move { key: string, from: string, to: string, hosts: LibraryChange[], cats: string }
const moves = computed<Move[]>(() => {
  const m = new Map<string, Move>()
  for (const c of result.value?.changes ?? []) {
    if (only.value === 'listed' && !c.listed)
      continue
    const key = `${c.from} ${c.to}`
    const x = m.get(key) ?? { key, from: c.from, to: c.to, hosts: [], cats: '' }
    x.hosts.push(c)
    m.set(key, x)
  }
  const out = [...m.values()].sort((a, b) => b.hosts.length - a.hosts.length)
  for (const x of out)
    x.cats = [...new Set(x.hosts.map(catName))].join('、')
  return out
})
const SHORT = 12
const expanded = ref<string[]>([])
const toggle = (k: string) => (expanded.value = expanded.value.includes(k) ? expanded.value.filter(x => x !== k) : [...expanded.value, k])

const newRules = computed(() => (result.value?.rules ?? []).filter(r => r.category))
const kept = computed(() => (result.value?.rules ?? []).length - newRules.value.length)

function apply() {
  if (!result.value)
    return
  emit('apply', applyConversion(source, result.value.rules))
  open.value = false
}
</script>

<template>
  <a-alert v-if="needed" type="info" show-icon>
    <template #title>
      这里还在用旧的内置规则集，它们不再更新
    </template>
    <template #description>
      新的规则库把网站分成 12 类，AI 全部归到一类，名单会自动更新。切换前可以先看哪些网站的出口会变。
      <div class="mt-2">
        <a-button size="small" type="primary" :loading="loading" @click="compare">
          对比并切换
        </a-button>
      </div>
    </template>
  </a-alert>

  <a-modal v-model:open="open" title="切换到新规则库" :width="760" ok-text="用新规则替换" cancel-text="先不换" @ok="apply">
    <div v-if="result" class="grid gap-4">
      <section class="grid gap-2">
        <div class="font-500">
          换成这 {{ newRules.length }} 条规则
        </div>
        <div class="sy-ls-rules">
          <div v-for="(r, i) in newRules" :key="i" class="sy-ls-rule">
            <span class="min-w-0 truncate">{{ r.note }}</span>
            <span class="text-sy-muted">→</span>
            <span class="min-w-0 truncate">{{ exitName(r.target) }}{{ r.enabled ? '' : '（停用）' }}</span>
          </div>
        </div>
        <div class="text-caption text-sy-muted">
          出口沿用你原来规则的设置，切换后每一类都可以单独改。
          <template v-if="kept">
            你自己的 {{ kept }} 条规则保留。
          </template>
        </div>
        <a-alert v-if="result.skipped.length" type="warning" show-icon :title="`第 ${result.skipped.map(i => i + 1).join('、')} 条用了组合条件、取反或别的条件，没有自动转换，会原样保留`" />
      </section>

      <section class="grid gap-2">
        <div class="flex flex-wrap items-center gap-2">
          <span class="font-500">出口会变的网站</span>
          <span class="flex-1" />
          <a-segmented v-model:value="only" size="small" :options="onlyOptions" aria-label="显示哪些网站" />
        </div>
        <div v-if="!moves.length" class="text-body-sm text-sy-muted">
          没有网站的出口会变。
        </div>
        <div v-for="m in moves" :key="m.key" class="sy-ls-move">
          <div class="text-body-sm">
            <b>{{ exitName(m.from) }} → {{ exitName(m.to) }}</b>
            <span class="text-sy-muted">　{{ m.hosts.length }} 个，现在归到：{{ m.cats }}</span>
          </div>
          <div class="mono text-caption text-sy-muted sy-ls-hosts">
            {{ (expanded.includes(m.key) ? m.hosts : m.hosts.slice(0, SHORT)).map(c => c.host).join('　') }}
            <a v-if="m.hosts.length > SHORT" role="button" tabindex="0" @click="toggle(m.key)" @keydown.enter.prevent="toggle(m.key)">{{ expanded.includes(m.key) ? '收起' : `还有 ${m.hosts.length - SHORT} 个` }}</a>
          </div>
        </div>
        <div class="text-caption text-sy-muted">
          对比了 {{ result.checked }} 个域名，不含国内网站和广告这两份长名单，也不含只按 IP、端口匹配的规则。
        </div>
      </section>
    </div>
  </a-modal>
</template>

<style scoped>
.sy-ls-rules {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 4px 16px;
}
.sy-ls-rule {
  display: grid;
  grid-template-columns: 9em auto minmax(0, 1fr);
  gap: 8px;
  font-size: 13px;
}
.sy-ls-move {
  display: grid;
  gap: 4px;
  padding: 8px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
.sy-ls-hosts { overflow-wrap: anywhere; }
</style>
