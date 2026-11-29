<script setup lang="ts">
import { ReloadOutlined } from '@antdv-next/icons'
import { computed, onMounted, ref } from 'vue'
import { ApiError, configApi } from '@/api'
import CodeBlock from '@/components/ui/CodeBlock.vue'
import { useAsync } from '@/composables/useAsync'

const problems = ref<string[]>([])
const cfg = useAsync(async () => {
  problems.value = []
  try {
    const { config } = await configApi.current()
    return prettify(config)
  }
  catch (e) {
    if (e instanceof ApiError)
      problems.value = e.problems.length ? e.problems : [e.message]
    throw e
  }
})

function prettify(s: string): string {
  try {
    return JSON.stringify(JSON.parse(s), null, 2)
  }
  catch {
    return s
  }
}

/** secret-looking JSON string values (password, uuid, private_key …) */
const SECRET_RE = /("(?:password|passwd|uuid|private_key|pre_shared_key|psk|secret|auth_str|obfs_password)"\s*:\s*)"(?:[^"\\]|\\.)*"/gi
const reveal = ref(false)
const shown = computed(() => {
  const v = cfg.data.value ?? ''
  return reveal.value ? v : v.replace(SECRET_RE, '$1"••••"')
})

onMounted(() => void cfg.run())
defineExpose({ reload: cfg.run })
</script>

<template>
  <div class="grid gap-3">
    <div class="flex flex-wrap items-center gap-2">
      <span class="text-body-sm color-ant-text-secondary">按当前设置即时生成的 sing-box 配置（不一定已经生效）。</span>
      <span class="flex-1" />
      <a-switch v-model:checked="reveal" size="small" aria-label="显示密码" />
      <span class="text-body-sm">显示密码</span>
      <a-button size="small" :loading="cfg.loading.value" @click="cfg.run()">
        <template #icon>
          <ReloadOutlined />
        </template>
        刷新
      </a-button>
    </div>
    <a-alert v-if="problems.length" type="error" show-icon title="当前配置无效">
      <template #description>
        <ul class="m-0 pl-4">
          <li v-for="p in problems" :key="p">
            {{ p }}
          </li>
        </ul>
      </template>
    </a-alert>
    <a-skeleton v-if="cfg.loading.value && !cfg.data.value" active />
    <CodeBlock v-else-if="cfg.data.value" :code="shown" />
  </div>
</template>
