<script setup lang="ts">
import type { ClashImportPreview, UserRuleSet } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { ApiError, rulesApi } from '@/api'
import { ruleSetSample, skipPlace, SUGGEST_META } from '@/utils/ruleLibrary'

/** 我的规则库 (v0.11): paste a Clash config / rule list → preview → import as an ordered group. */
const props = defineProps<{ saving: boolean }>()
const emit = defineEmits<{ import: [sets: UserRuleSet[]] }>()
const open = defineModel<boolean>('open', { required: true })

const text = ref('')
const group = ref('我的 Clash 规则')
const loading = ref(false)
const error = ref('')
const preview = ref<ClashImportPreview | null>(null)

watch(open, (v) => {
  if (v) {
    preview.value = null
    error.value = ''
  }
})

async function runPreview() {
  loading.value = true
  error.value = ''
  try {
    preview.value = await rulesApi.importPreview(text.value, group.value.trim())
  }
  catch (e) {
    preview.value = null
    error.value = e instanceof ApiError ? [e.message, ...e.problems].filter(Boolean).join('：') : '预览失败，请稍后再试'
  }
  finally {
    loading.value = false
  }
}

const blocked = computed(() => !preview.value || !preview.value.sets.length || (preview.value.problems?.length ?? 0) > 0)
/** skipped rules the user may want to re-create (they had a place in the order) */
const placed = computed(() => (preview.value?.skipped ?? []).filter(s => s.after >= 0))
const ignored = computed(() => (preview.value?.skipped ?? []).filter(s => s.after < 0))
const showIgnored = ref(false)

function confirm() {
  if (preview.value && !blocked.value)
    emit('import', preview.value.sets)
}
function back() {
  preview.value = null
}
</script>

<template>
  <a-modal v-model:open="open" title="导入 Clash 规则" :width="720" :footer="null" :mask-closable="!text">
    <template v-if="!preview">
      <div class="text-body-sm color-ant-text-secondary mb-3">
        粘贴整份 Clash 配置（会读取 <span class="mono">rules:</span> 和 <span class="mono">prepend-rules:</span>），或一行一条的规则，例如
        <span class="mono">DOMAIN-SUFFIX,openai.com,专线</span>。会按原来的顺序拆成一组规则集，<b>导入后不会自动生效</b>，需要你在规则里选用并指定出口。节点、DNS 等其它内容不会导入。
      </div>
      <a-form layout="vertical" @submit.prevent>
        <a-form-item label="规则组名称" extra="同一次导入的规则集归在这个名字下，方便一起管理">
          <a-input v-model:value="group" :maxlength="32" class="max-w-[320px]" placeholder="例如 我的 Clash 规则" />
        </a-form-item>
        <a-form-item label="Clash 配置或规则">
          <a-textarea v-model:value="text" :auto-size="{ minRows: 8, maxRows: 16 }" class="mono" placeholder="rules:&#10;  - DOMAIN-SUFFIX,openai.com,专线&#10;  - DOMAIN-SUFFIX,qq.com,DIRECT&#10;  - MATCH,小小" />
        </a-form-item>
      </a-form>
      <a-alert v-if="error" type="error" show-icon :title="error" class="mb-3" />
      <div class="flex justify-end gap-2">
        <a-button @click="open = false">
          取消
        </a-button>
        <a-button type="primary" :loading="loading" :disabled="!text.trim() || !group.trim()" @click="runPreview">
          预览
        </a-button>
      </div>
    </template>

    <template v-else>
      <div class="grid gap-3">
        <div class="text-body-sm">
          读了 <b>{{ preview.stats.rules }}</b> 条规则，导入 <b>{{ preview.stats.imported }}</b> 条，拆成 <b>{{ preview.sets.length }}</b> 个规则集（规则组「{{ preview.group }}」）。
          <span v-if="preview.stats.dead" class="color-ant-text-tertiary">{{ preview.stats.dead }} 条和前面的规则重复、永远轮不到，已去掉；</span>
          <span v-if="preview.stats.covered" class="color-ant-text-tertiary">{{ preview.stats.covered }} 条已被同组更宽的条件覆盖，已合并。</span>
        </div>
        <a-alert v-for="p in preview.problems ?? []" :key="p" type="error" show-icon :title="p" />
        <a-alert v-for="w in preview.warnings ?? []" :key="w" type="warning" show-icon :title="w" />
        <a-alert v-if="preview.stats.final" type="info" show-icon>
          <template #title>
            最后的兜底规则 <span class="mono">MATCH,{{ preview.stats.final }}</span> 没有导入：它就是设备或订阅方案的「默认出口」，请在那里设置。
          </template>
        </a-alert>

        <div class="text-body-sm font-500">
          规则集（按这个顺序引用，效果和原来的 Clash 一致）
        </div>
        <div class="grid gap-2 sim-list">
          <div v-for="s in preview.sets" :key="s.name" class="ci-row">
            <div class="flex flex-wrap items-center gap-2">
              <span class="mono text-caption color-ant-text-tertiary">#{{ s.order }}</span>
              <span class="font-500">原分组：{{ s.origin }}</span>
              <span v-if="s.suggest" class="sy-chip" :class="`sy-chip-${SUGGEST_META[s.suggest].tone}`">{{ SUGGEST_META[s.suggest].text }}</span>
              <span class="mono text-caption color-ant-text-tertiary">{{ s.name }}</span>
            </div>
            <div class="text-caption color-ant-text-tertiary ci-sum">
              {{ ruleSetSample(s.rules) }}
            </div>
          </div>
        </div>

        <template v-if="placed.length">
          <div class="text-body-sm font-500">
            需要手动补的规则（{{ placed.length }} 条，规则集里放不下）
          </div>
          <div class="grid gap-1">
            <div v-for="(s, i) in placed" :key="i" class="text-caption">
              <span class="mono">{{ s.line }}</span>
              <span class="color-ant-text-tertiary"> — {{ skipPlace(s.after, preview.sets.length) }}。{{ s.reason }}</span>
            </div>
          </div>
        </template>
        <div v-if="ignored.length" class="text-caption">
          <a role="button" tabindex="0" @click="showIgnored = !showIgnored" @keydown.enter.prevent="showIgnored = !showIgnored">
            {{ showIgnored ? '收起' : `另有 ${ignored.length} 条无需处理（格式不对或兜底规则）` }}
          </a>
          <div v-if="showIgnored" class="grid gap-1 mt-1">
            <div v-for="(s, i) in ignored" :key="i">
              <span class="mono">{{ s.line }}</span><span class="color-ant-text-tertiary"> — {{ s.reason }}</span>
            </div>
          </div>
        </div>

        <div class="flex justify-end gap-2">
          <a-button @click="back">
            返回修改
          </a-button>
          <a-button type="primary" :disabled="blocked" :loading="props.saving" @click="confirm">
            导入 {{ preview.sets.length }} 个规则集
          </a-button>
        </div>
      </div>
    </template>
  </a-modal>
</template>

<style scoped>
.sim-list { max-height: 320px; overflow-y: auto; }
.ci-row {
  padding: 8px 10px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.ci-sum { overflow-wrap: anywhere; }
</style>
