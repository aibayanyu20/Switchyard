<script setup lang="ts">
import type { ParseResponse } from '@/api'
import { computed, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import { useAction } from '@/composables/useAsync'
import ImportPreview from './ImportPreview.vue'
import { detectImportInput, urlHost } from './nodeUtils'

defineProps<{ sourceOptions: { value: string }[] }>()
const emit = defineEmits<{ imported: [count: number], switchTab: [tab: 'paste', text: string] }>()

const url = defineModel<string>('url', { default: '' })
const source = ref('')
const preview = ref<ParseResponse | null>(null)

watch(url, () => { preview.value = null })

const host = computed(() => urlHost(url.value))
const kind = computed(() => detectImportInput(url.value))
const canPreview = computed(() => kind.value === 'url')
const urlError = computed(() => {
  if (kind.value === 'empty' || kind.value === 'url')
    return ''
  if (kind.value === 'links')
    return '这看起来是节点链接（单个节点），不是订阅地址。'
  return '订阅地址应以 http:// 或 https:// 开头。'
})

const { pending: parsing, exec: parse } = useAction(async () => {
  preview.value = await nodesApi.parseUrl(url.value.trim())
})

const { pending: importing, exec: doImport } = useAction(async () => {
  const res = await nodesApi.importUrl(url.value.trim(), source.value.trim())
  emit('imported', res.nodes?.length ?? 0)
})

const count = computed(() => preview.value?.nodes?.length ?? 0)
</script>

<template>
  <div class="grid gap-3">
    <div class="text-[13px] color-ant-text-secondary">
      把机场（代理服务商）给你的「订阅链接」粘贴到下面。系统会自动下载里面的全部节点，并显示剩余流量和到期时间。
    </div>
    <a-input
      v-model:value="url"
      placeholder="https://example.com/api/v1/client/subscribe?token=…"
      allow-clear
      class="mono-input"
      aria-label="订阅链接"
      @press-enter="canPreview && parse()"
    />
    <div v-if="urlError" class="text-[12.5px] color-ant-error flex flex-wrap items-center gap-2">
      {{ urlError }}
      <a v-if="kind === 'links'" @click.prevent="emit('switchTab', 'paste', url)">改用「粘贴链接/配置」导入</a>
    </div>
    <div>
      <a-button type="primary" ghost :disabled="!canPreview" :loading="parsing" @click="parse()">
        预览
      </a-button>
      <span class="ml-2 text-[12px] color-ant-text-tertiary">先看看里面有什么，确认无误再导入</span>
    </div>

    <template v-if="preview">
      <a-divider class="my-1!" />
      <ImportPreview :nodes="preview.nodes ?? []" :errors="preview.errors ?? []" :subscription="preview.subscription" />
      <div class="sy-import-bar">
        <span class="text-[13px] color-ant-text-secondary">分组名称</span>
        <a-auto-complete v-model:value="source" :options="sourceOptions" :placeholder="host || '例如：机场 A'" class="w-[220px]" />
        <span class="text-[12px] color-ant-text-tertiary">不填就用 {{ host }}</span>
        <span class="flex-1" />
        <a-button type="primary" :disabled="!count" :loading="importing" @click="doImport()">
          导入 {{ count }} 个节点
        </a-button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.mono-input :deep(input) {
  font-family: var(--sy-font-mono);
  font-size: 13px;
}
.sy-import-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--sy-line);
}
</style>
