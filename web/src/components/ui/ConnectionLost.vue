<script setup lang="ts">
import { DisconnectOutlined } from '@antdv-next/icons'
import { ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useUiStore } from '@/stores/ui'
import AuthShell from './AuthShell.vue'
import CodeBlock from './CodeBlock.vue'
import EmptyState from './EmptyState.vue'

/** /offline: shown when /api/auth/state cannot be reached. 重试 goes back to ?redirect. */
const route = useRoute()
const router = useRouter()
const auth = useAuthStore()
const ui = useUiStore()
const retrying = ref(false)
const failed = ref(false)

async function retry() {
  retrying.value = true
  failed.value = false
  try {
    await auth.refresh()
    ui.setOffline(false)
    const r = typeof route.query.redirect === 'string' && route.query.redirect.startsWith('/') && !route.query.redirect.startsWith('/offline') ? route.query.redirect : '/'
    await router.replace(r)
  }
  catch {
    failed.value = true
  }
  finally {
    retrying.value = false
  }
}
</script>

<template>
  <AuthShell>
    <EmptyState :icon="DisconnectOutlined" tone="bad" title="连不上 Switchyard 服务" class="py-2!">
      <template #action>
        <div class="w-full flex flex-col gap-3 text-left">
          <div class="text-body-sm color-[var(--sy-muted)]">
            检查服务是否在运行：
          </div>
          <CodeBlock inline code="sudo systemctl status switchyard" what="命令" />
          <div class="text-body-sm color-[var(--sy-muted)]">
            Docker：
          </div>
          <CodeBlock inline code="docker compose ps" what="命令" />
          <a-alert v-if="failed" type="error" show-icon title="还是连不上，请稍后再试" />
          <a-button type="primary" size="large" block :loading="retrying" @click="retry">
            重试
          </a-button>
        </div>
      </template>
    </EmptyState>
  </AuthShell>
</template>
