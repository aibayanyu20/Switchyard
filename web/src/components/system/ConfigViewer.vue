<script setup lang="ts">
import { ReloadOutlined } from '@antdv-next/icons'
import { onMounted, ref } from 'vue'
import { ApiError, configApi } from '@/api'
import { useAsync } from '@/composables/useAsync'
import CodeBlock from './CodeBlock.vue'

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

onMounted(() => void cfg.run())
defineExpose({ reload: cfg.run })
</script>

<template>
  <div class="grid gap-3">
    <div class="flex items-center gap-2">
      <span class="text-[13px] color-ant-text-secondary">根据当前数据库内容即时生成（未必已应用）。</span>
      <span class="flex-1" />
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
    <CodeBlock v-else-if="cfg.data.value" :code="cfg.data.value" />
  </div>
</template>
