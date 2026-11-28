<script setup lang="ts">
import type { ExplainResult } from '@/api/types'
import { ref } from 'vue'
import { devicesApi } from '@/api'
import OutboundTag from '@/components/common/OutboundTag.vue'

const props = defineProps<{ deviceId: number, dirty: boolean }>()
const emit = defineEmits<{ result: [r: ExplainResult | null] }>()

const target = ref('')
const loading = ref(false)
const result = ref<ExplainResult | null>(null)

async function run() {
  const t = target.value.trim()
  if (!t)
    return
  loading.value = true
  try {
    result.value = await devicesApi.explain(props.deviceId, t)
    emit('result', result.value)
  }
  catch {
    result.value = null
    emit('result', null)
  }
  finally {
    loading.value = false
  }
}

function clear() {
  result.value = null
  emit('result', null)
}

const examples = ['api.openai.com', 'github.com:22', 'www.bilibili.com', '192.168.1.8', 'netflix.com']
function tryExample(x: string) {
  target.value = x
  void run()
}
</script>

<template>
  <a-card title="规则测试" variant="borderless">
    <a-input-search
      v-model:value="target"
      placeholder="域名、IP 或 host:port，例如 api.openai.com"
      enter-button="测试"
      :loading="loading"
      allow-clear
      class="mono-input"
      @search="run"
      @clear="clear"
    />
    <div class="mt-2 text-[12px] color-ant-text-tertiary flex flex-wrap gap-x-2">
      试试：
      <a v-for="x in examples" :key="x" class="mono" @click.prevent="tryExample(x)">{{ x }}</a>
    </div>
    <a-alert v-if="dirty" type="warning" class="mt-3" show-icon title="测试基于已保存的规则，当前有未保存的修改" />
    <div v-if="result" class="mt-3 grid gap-2" aria-live="polite">
      <div class="flex flex-wrap items-center gap-2">
        <span class="mono">{{ result.host }}<template v-if="result.port">:{{ result.port }}</template></span>
        <a-tag :bordered="false">
          {{ result.isIp ? 'IP' : '域名' }}
        </a-tag>
        <span class="color-ant-text-tertiary">→</span>
        <OutboundTag :value="result.outbound" />
      </div>
      <div class="text-[13px]">
        {{ result.reason }}
      </div>
      <a-alert v-if="result.uncertain?.length" type="warning" show-icon>
        <template #title>
          规则 {{ result.uncertain.map(i => `#${i + 1}`).join('、') }} 无法离线判断，已跳过；实际运行时它们可能先命中（原因见上）。
        </template>
      </a-alert>
    </div>
  </a-card>
</template>

<style scoped>
.mono-input :deep(input) {
  font-family: var(--sy-font-mono);
  font-size: 13px;
}
</style>
