<script setup lang="ts">
import type { RelayBinaries } from '@/api/types'
import { CopyOutlined } from '@antdv-next/icons'
import { onMounted, ref, useTemplateRef } from 'vue'
import { ApiError, relaysApi } from '@/api'
import { useClipboard } from '@/composables/useClipboard'
import { feedback } from '@/utils/feedback'
import { formatBytes } from '@/utils/gateway'

/**
 * 离线安装包: cached sing-box tarballs used when deploying relays; manual upload when the panel
 * can't download them. Body only (the relays page wraps it in a collapsible SectionCard).
 */
const data = ref<RelayBinaries | null>(null)
const failed = ref(false)
const uploading = ref<string | null>(null)
const fileInput = useTemplateRef<HTMLInputElement>('fileInput')
const { copy } = useClipboard()
let target = ''

async function load() {
  try {
    data.value = await relaysApi.binaries()
    failed.value = false
  }
  catch {
    failed.value = true
  }
}
onMounted(load)

function pick(arch: string) {
  target = arch
  fileInput.value?.click()
}

async function onFile(e: Event) {
  const input = e.target as HTMLInputElement
  const f = input.files?.[0]
  input.value = ''
  if (!f || !target)
    return
  uploading.value = target
  try {
    await relaysApi.uploadBinary(target, f)
    feedback.message.success(`已上传 ${target} 安装包`)
    await load()
  }
  catch (err) {
    feedback.message.error(err instanceof ApiError ? err.message : '上传失败')
  }
  finally {
    uploading.value = null
  }
}

const short = (sha: string) => sha.length > 16 ? `${sha.slice(0, 12)}…${sha.slice(-4)}` : sha
</script>

<template>
  <a-alert v-if="failed" type="info" show-icon title="读取安装包状态失败" />
  <a-skeleton v-else-if="!data" active :paragraph="{ rows: 2 }" />
  <div v-else class="grid gap-3">
    <div class="text-body-sm text-sy-muted sy-break">
      部署中转机时需要 sing-box {{ data.version }}。面板会自动从 GitHub 下载{{ data.mirror ? `（加速前缀 ${data.mirror}）` : '' }}；下载不了时，可以在别的电脑上下载 sing-box-{{ data.version }}-linux-&lt;arch&gt;.tar.gz 后在这里上传。
    </div>
    <div v-for="it in data.items" :key="it.arch" class="sy-bin">
      <span class="mono font-500 w-[64px]">{{ it.arch }}</span>
      <span class="sy-chip" :class="it.cached ? 'sy-chip-ok' : 'sy-chip-plain'">
        {{ it.cached ? `已缓存 · ${formatBytes(it.size)}` : '未缓存' }}
      </span>
      <span v-if="it.sha256" class="sy-row gap-1! min-w-0 flex-1">
        <span class="mono text-caption text-sy-faint sy-break" :title="`sha256 ${it.sha256}`">sha256 {{ short(it.sha256) }}</span>
        <a-tooltip title="复制 sha256">
          <a-button type="text" size="small" aria-label="复制 sha256" @click="copy(it.sha256, 'sha256')">
            <template #icon>
              <CopyOutlined />
            </template>
          </a-button>
        </a-tooltip>
      </span>
      <span v-else class="flex-1" />
      <a-button size="small" :loading="uploading === it.arch" :disabled="!!uploading" @click="pick(it.arch)">
        上传安装包
      </a-button>
    </div>
    <input ref="fileInput" type="file" accept=".tar.gz,.tgz,application/gzip" class="hidden!" @change="onFile">
  </div>
</template>

<style scoped>
.sy-bin {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  padding: 8px 12px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-md);
}
</style>
