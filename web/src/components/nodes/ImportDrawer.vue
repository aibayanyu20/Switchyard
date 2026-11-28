<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useNodesStore } from '@/stores/nodes'
import { feedback } from '@/utils/feedback'
import PasteImport from './PasteImport.vue'
import SubscriptionImport from './SubscriptionImport.vue'

type Tab = 'subscription' | 'paste'

const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ imported: [count: number] }>()

const nodesStore = useNodesStore()
const tab = ref<Tab>('subscription')
const subUrl = ref('')
const pasteText = ref('')

watch(open, (v) => {
  if (v) {
    tab.value = 'subscription'
    subUrl.value = ''
    pasteText.value = ''
  }
})

const sourceOptions = computed(() => nodesStore.sources.filter(Boolean).map(s => ({ value: s })))

const items = [
  { key: 'subscription', label: '订阅链接' },
  { key: 'paste', label: '粘贴链接/配置' },
]

function switchTab(to: Tab, text: string) {
  if (to === 'subscription')
    subUrl.value = text
  else pasteText.value = text
  tab.value = to
}

async function onImported(n: number) {
  feedback.message.success(`已导入 ${n} 个节点`)
  await nodesStore.load()
  emit('imported', n)
  open.value = false
}
</script>

<template>
  <a-drawer v-model:open="open" title="导入节点" :size="720" destroy-on-hidden>
    <a-tabs v-model:active-key="tab" :items="items">
      <template #contentRender="{ item }">
        <SubscriptionImport
          v-if="item.key === 'subscription'"
          v-model:url="subUrl"
          :source-options="sourceOptions"
          @imported="onImported"
          @switch-tab="switchTab"
        />
        <PasteImport
          v-else
          v-model:text="pasteText"
          :source-options="sourceOptions"
          @imported="onImported"
          @switch-tab="switchTab"
        />
      </template>
    </a-tabs>
  </a-drawer>
</template>
