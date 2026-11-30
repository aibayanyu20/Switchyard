<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { fetchServerOptions } from '@/utils/fetchVia'

/**
 * 「下载订阅经由」 picker: value 0 = 直接下载; otherwise one of 我的服务器 (any role) whose saved SSH
 * login downloads the subscription. Servers without saved credentials are shown disabled.
 */
const props = withDefaults(defineProps<{
  size?: 'small' | 'middle' | 'large'
}>(), { size: 'middle' })
const model = defineModel<number | undefined>('value')

const relays = useRelaysStore()
onMounted(() => { void relays.ensure() })

// the value the form opened with stays selectable even if it became unusable
const initial = ref(model.value ?? 0)
const options = computed(() => fetchServerOptions(relays.relays, initial.value))
const current = computed(() => options.value.find(o => o.value === (model.value ?? 0)))
</script>

<template>
  <div>
    <a-select v-model:value="model" class="w-full" :options="options" :size="props.size" :loading="relays.loading" popup-match-select-width>
      <template #optionRender="{ option }">
        <div class="flex items-center justify-between gap-3">
          <span class="truncate" :class="{ 'color-ant-text-tertiary': option.data?.disabled }">{{ option.label }}</span>
          <span v-if="option.data?.hint" class="text-caption color-ant-text-tertiary shrink-0">{{ option.data.hint }}</span>
        </div>
      </template>
    </a-select>
    <div v-if="current?.hint" class="text-caption text-sy-warn mt-1">
      这台服务器{{ current.hint }}，下载会失败。请先在「我的服务器」里保存 SSH 凭据并完成连接检查
    </div>
  </div>
</template>
