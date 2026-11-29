<script setup lang="ts">
import type { NodeShareResponse } from '@/api/types'
import { QRCode } from 'antdv-next'
import { computed, ref, shallowRef, watch } from 'vue'
import { serversApi } from '@/api'
import CopyField from '@/components/common/CopyField.vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { shareWarnings } from '@/utils/servers'

/**
 * 分享节点: share link(s) with a QR code, plus the sing-box outbound JSON (incl. the
 * certificate pin). Fetched when opened, dropped when closed (never cached / logged).
 */
const props = defineProps<{ nodeId: number | null, nodeName?: string }>()
const open = defineModel<boolean>('open', { required: true })

const loading = ref(false)
const error = ref('')
const data = shallowRef<NodeShareResponse | null>(null)

watch([open, () => props.nodeId], async ([o, id]) => {
  data.value = null
  error.value = ''
  if (!o || !id)
    return
  loading.value = true
  try {
    data.value = await serversApi.share(id)
  }
  catch (e) {
    error.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    loading.value = false
  }
}, { immediate: true })

const warnings = computed(() => (data.value ? shareWarnings(data.value.links, data.value.warning) : []))
const json = computed(() => (data.value ? JSON.stringify(data.value.singbox, null, 2) : ''))
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="`分享节点${nodeName ? ` · ${nodeName}` : ''}`" :width="600" mask-closable>
    <a-spin v-if="loading" class="block! py-8" />
    <a-alert v-else-if="error" type="error" show-icon :title="error" />
    <div v-else-if="data" class="grid gap-4">
      <a-alert v-for="w in warnings" :key="w" type="info" show-icon :title="w" />
      <div v-for="(l, i) in data.links" :key="i" class="sy-share">
        <div v-if="data.qr" class="sy-share-qr">
          <QRCode :value="l.text" :size="168" :bordered="false" color="#000000" bg-color="#ffffff" />
        </div>
        <div class="min-w-0 flex-1 grid gap-2">
          <div class="text-body-sm text-sy-muted">
            用支持该协议的客户端扫码，或复制链接导入
          </div>
          <CopyField label="分享链接" :value="l.text" />
        </div>
      </div>
      <div class="grid gap-1.5">
        <div class="text-body-sm font-500">
          sing-box 出站配置
        </div>
        <div class="text-caption text-sy-faint">
          包含证书指纹，粘贴到 sing-box 配置的 outbounds 里即可使用。请勿公开分享：拿到它的人都能用你的服务器。
        </div>
        <CodeBlock :code="json" language="json" height="260px" what="sing-box 配置" />
      </div>
    </div>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-share {
  display: flex;
  flex-wrap: wrap;
  gap: 16px;
  align-items: center;
  min-width: 0;
}
.sy-share-qr {
  flex: none;
  padding: 8px;
  border-radius: var(--sy-radius-lg);
  background: #fff;
  border: 1px solid var(--sy-line);
}
</style>
