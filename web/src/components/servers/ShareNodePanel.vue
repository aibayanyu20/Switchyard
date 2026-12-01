<script setup lang="ts">
import type { NodeShareResponse } from '@/api/types'
import { QRCode } from 'antdv-next'
import { computed, ref, shallowRef, watch } from 'vue'
import { serversApi } from '@/api'
import CopyField from '@/components/common/CopyField.vue'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import { shareWarnings } from '@/utils/servers'

/**
 * 分享节点 body (v0.18): share link(s) with a QR code, plus the sing-box outbound JSON (incl. the
 * certificate pin). Fetched for `nodeId`, dropped when it changes / unmounts (never cached / logged).
 * `compact` (inline, e.g. the add-server wizard's 完成 step): QR behind a 显示二维码 toggle,
 * the sing-box JSON shorter. ShareNodeModal wraps this for the single-modal uses.
 */
const props = withDefaults(defineProps<{ nodeId: number | null, compact?: boolean }>(), { compact: false })

const loading = ref(false)
const error = ref('')
const data = shallowRef<NodeShareResponse | null>(null)
const qrOpen = ref<number | null>(null)
let seq = 0

watch(() => props.nodeId, async (id) => {
  const my = ++seq
  data.value = null
  error.value = ''
  qrOpen.value = null
  if (!id)
    return
  loading.value = true
  try {
    const r = await serversApi.share(id)
    if (my === seq)
      data.value = r
  }
  catch (e) {
    if (my === seq)
      error.value = e instanceof Error ? e.message : String(e)
  }
  finally {
    if (my === seq)
      loading.value = false
  }
}, { immediate: true })

const warnings = computed(() => (data.value ? shareWarnings(data.value.links, data.value.warning) : []))
const json = computed(() => (data.value ? JSON.stringify(data.value.singbox, null, 2) : ''))
function showQr(i: number) {
  return !!data.value?.qr && (!props.compact || qrOpen.value === i)
}
</script>

<template>
  <a-spin v-if="loading" class="block! py-8" />
  <a-alert v-else-if="error" type="error" show-icon :title="error" />
  <div v-else-if="data" class="grid gap-4">
    <a-alert v-for="w in warnings" :key="w" type="info" show-icon :title="w" />
    <div v-for="(l, i) in data.links" :key="i" class="sy-share">
      <div v-if="showQr(i)" class="sy-share-qr">
        <QRCode :value="l.text" :size="168" :bordered="false" color="#000000" bg-color="#ffffff" />
      </div>
      <div class="min-w-0 flex-1 grid gap-2">
        <div class="text-body-sm text-sy-muted">
          用支持该协议的客户端扫码，或复制链接导入
        </div>
        <CopyField label="分享链接" :value="l.text" />
        <div v-if="compact && data.qr">
          <a-button size="small" type="link" class="px-0!" :aria-expanded="qrOpen === i" @click="qrOpen = qrOpen === i ? null : i">
            {{ qrOpen === i ? '收起二维码' : '显示二维码' }}
          </a-button>
        </div>
      </div>
    </div>
    <div class="grid gap-1.5">
      <div class="text-body-sm font-500">
        sing-box 出站配置
      </div>
      <div class="text-caption text-sy-faint">
        包含证书指纹，粘贴到 sing-box 配置的 outbounds 里即可使用。请勿公开分享：拿到它的人都能用你的服务器。
      </div>
      <CodeBlock :code="json" language="json" :height="compact ? '180px' : '260px'" what="sing-box 配置" />
    </div>
  </div>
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
