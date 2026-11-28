<script setup lang="ts">
import type { LineError, Node } from '@/api/types'
import { computed, ref, watch } from 'vue'
import { nodesApi } from '@/api'
import { useAction } from '@/composables/useAsync'
import ImportPreview from './ImportPreview.vue'
import { detectImportInput } from './nodeUtils'

defineProps<{ sourceOptions: { value: string }[] }>()
const emit = defineEmits<{ imported: [count: number], switchTab: [tab: 'subscription', text: string] }>()

const text = defineModel<string>('text', { default: '' })
const source = ref('')
const preview = ref<{ nodes: Node[], errors: LineError[] } | null>(null)

watch(text, () => { preview.value = null })

const looksLikeUrl = computed(() => detectImportInput(text.value) === 'url')

const { pending: parsing, exec: parse } = useAction(async () => {
  const res = await nodesApi.parse(text.value)
  preview.value = { nodes: res.nodes ?? [], errors: res.errors ?? [] }
})

const { pending: importing, exec: doImport } = useAction(async () => {
  const res = await nodesApi.import(text.value, source.value.trim())
  emit('imported', res.nodes?.length ?? 0)
})

const count = computed(() => preview.value?.nodes.length ?? 0)
</script>

<template>
  <div class="grid gap-3">
    <div class="text-[13px] color-ant-text-secondary">
      每行一个节点分享链接（vless:// vmess:// ss:// trojan:// hysteria2:// tuic:// socks:// http:// anytls://），也可以粘贴 base64 订阅内容。
    </div>
    <a-textarea v-model:value="text" :rows="8" placeholder="vless://…&#10;trojan://…" class="mono" spellcheck="false" aria-label="节点链接或配置" />
    <a-alert v-if="looksLikeUrl" type="info" show-icon>
      <template #title>
        这像是一个订阅链接
      </template>
      <template #description>
        订阅链接请用「订阅链接」页导入，系统会帮你下载里面的节点。
        <a @click.prevent="emit('switchTab', 'subscription', text.trim())">切换过去</a>
      </template>
    </a-alert>
    <div>
      <a-button type="primary" ghost :disabled="!text.trim()" :loading="parsing" @click="parse()">
        预览
      </a-button>
    </div>

    <template v-if="preview">
      <a-divider class="my-1!" />
      <ImportPreview :nodes="preview.nodes" :errors="preview.errors" />
      <div class="sy-import-bar">
        <span class="text-[13px] color-ant-text-secondary">分组名称</span>
        <a-auto-complete v-model:value="source" :options="sourceOptions" placeholder="可选，例如：自建节点" class="w-[220px]" />
        <span class="flex-1" />
        <a-button type="primary" :disabled="!count" :loading="importing" @click="doImport()">
          导入 {{ count }} 个节点
        </a-button>
      </div>
    </template>
  </div>
</template>

<style scoped>
.sy-import-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding-top: 12px;
  border-top: 1px solid var(--sy-line);
}
</style>
