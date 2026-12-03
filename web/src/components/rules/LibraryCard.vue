<script setup lang="ts">
import type { LibrarySet } from '@/api/types'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { rulesApi } from '@/api'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { SUGGEST_META } from '@/utils/ruleLibrary'

/** v0.22 内置规则库: the built-in categories, read-only, with their content. */
const store = useRuleSetsStore()
const sets = computed(() => [...store.library].sort((a, b) => a.order - b.order))
const updated = computed(() => (store.libraryUpdatedAt ? new Date(store.libraryUpdatedAt).toLocaleDateString('zh-CN') : ''))

const current = ref<LibrarySet | null>(null)
const q = ref('')
const entries = ref<string[]>([])
const total = ref(0)
const loading = ref(false)
let seq = 0
async function load() {
  if (!current.value)
    return
  const n = ++seq
  loading.value = true
  try {
    const r = await rulesApi.libraryEntries(current.value.name, q.value)
    if (n === seq) {
      entries.value = r.entries
      total.value = r.total
    }
  }
  catch {
    // message already shown by the http client
  }
  finally {
    if (n === seq)
      loading.value = false
  }
}
let timer: ReturnType<typeof setTimeout> | undefined
watch(q, () => {
  clearTimeout(timer)
  timer = setTimeout(() => void load(), 250)
})
onBeforeUnmount(() => clearTimeout(timer))
function show(s: LibrarySet) {
  current.value = s
  entries.value = []
  total.value = 0
  if (q.value)
    q.value = ''
  void load()
}
</script>

<template>
  <SectionCard title="内置规则库" :description="`常见网站分好了类，名单每天自动更新${updated ? `，最近更新 ${updated}` : ''}`">
    <div class="text-body-sm text-sy-muted mb-3">
      这里只是名单，不会自动生效。要用时加一条规则：条件选「规则集」，再选分类和出口。几类一起用时按下面的序号排列，先命中的生效。想补充网站，就在这条规则里再选上一个自己的规则集。
    </div>
    <a-skeleton v-if="!sets.length && store.loading" active />
    <div class="sy-lib">
      <button v-for="s in sets" :key="s.name" type="button" class="sy-lib-row" @click="show(s)">
        <span class="sy-lib-title">
          <span class="text-sy-faint">{{ s.order }}</span>
          <span class="font-500">{{ s.label }}</span>
          <span class="sy-chip" :class="`sy-chip-${SUGGEST_META[s.suggest].tone}`">{{ SUGGEST_META[s.suggest].text }}</span>
          <span v-if="s.optional" class="sy-chip">需要时再加</span>
          <span class="text-caption text-sy-faint ml-auto">{{ s.count }} 条</span>
        </span>
        <span class="text-caption text-sy-muted">{{ s.desc }}</span>
      </button>
    </div>

    <a-drawer :open="!!current" :title="current?.label" :size="480" @close="current = null">
      <div v-if="current" class="grid gap-3">
        <div class="text-body-sm text-sy-muted">
          {{ current.desc }}
        </div>
        <a-input v-model:value="q" allow-clear placeholder="搜索域名，例如 claude" aria-label="搜索这一类里的域名" />
        <div class="text-caption text-sy-faint">
          {{ q ? `找到 ${total} 条` : `共 ${total} 条` }}{{ total > entries.length && entries.length ? `，显示前 ${entries.length} 条` : '' }}。域名都包含子域名，带 = 的只算这一个。
        </div>
        <a-spin :spinning="loading">
          <div class="mono text-caption sy-lib-entries">
            <div v-for="e in entries" :key="e">
              {{ e }}
            </div>
            <div v-if="!entries.length && !loading" class="text-sy-muted">
              没有找到
            </div>
          </div>
        </a-spin>
        <div v-if="current.lists.length" class="text-caption text-sy-faint">
          社区名单：{{ current.lists.join('、') }}
        </div>
      </div>
    </a-drawer>
  </SectionCard>
</template>

<style scoped>
.sy-lib {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 340px), 1fr));
  gap: 8px;
}
.sy-lib-row {
  display: grid;
  align-content: start;
  gap: 4px;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  text-align: left;
  cursor: pointer;
}
.sy-lib-row:hover,
.sy-lib-row:focus-visible { border-color: var(--sy-accent); outline: none; }
.sy-lib-title { display: flex; flex-wrap: wrap; align-items: center; gap: 4px 8px; }
.sy-lib-entries { display: grid; gap: 2px; overflow-wrap: anywhere; min-height: 60px; }
</style>
