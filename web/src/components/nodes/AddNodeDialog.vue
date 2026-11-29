<script setup lang="ts">
import type { Node } from '@/api/types'
import type { AddNodeTab } from '@/stores/ui'
import { computed, ref, useTemplateRef, watch } from 'vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useNodesStore } from '@/stores/nodes'
import { feedback } from '@/utils/feedback'
import NodeManualForm from './NodeManualForm.vue'
import NodePasteImport from './NodePasteImport.vue'

/**
 * 添加节点 / 编辑节点 (v0.8). Contract (kept from G0): v-model:open, tab?: 'paste' | 'manual',
 * emits imported(count). Additions: `node` opens 编辑节点 (manual form only), emits saved(node).
 * After an import the new nodes are tested right away and a 「导入完成：…」 toast follows.
 */
const props = withDefaults(defineProps<{ tab?: AddNodeTab, node?: Node | null }>(), { tab: 'paste', node: null })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ imported: [count: number], saved: [node: Node] }>()

const nodesStore = useNodesStore()
const active = ref<AddNodeTab>(props.tab)
watch(open, (v) => {
  if (v)
    active.value = props.node ? 'manual' : props.tab
})

const editing = computed(() => !!props.node)
const title = computed(() => editing.value ? '编辑节点' : '添加节点')
const tabOptions = [
  { label: '粘贴导入（推荐）', value: 'paste' },
  { label: '手动填写', value: 'manual' },
]

const paste = useTemplateRef<InstanceType<typeof NodePasteImport>>('paste')
const manual = useTemplateRef<InstanceType<typeof NodeManualForm>>('manual')

async function onImported({ count, ids }: { count: number, ids: number[] }) {
  open.value = false
  try {
    await nodesStore.load()
  }
  catch {}
  if (!count) {
    feedback.message.info('没有导入新节点')
    emit('imported', 0)
    return
  }
  try {
    const { ok, bad } = await nodesStore.testLatency(ids)
    feedback.message.success(`导入完成：${ok} 个可用，${bad} 个超时`)
  }
  catch {
    feedback.message.success(`已导入 ${count} 个节点`)
  }
  emit('imported', count)
}

async function saveManual(test: boolean) {
  if (await manual.value?.save(test))
    open.value = false
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="title" :width="640">
    <a-segmented
      v-if="!editing"
      v-model:value="active"
      :options="tabOptions"
      block
      class="mb-4"
      aria-label="添加方式"
    />
    <NodePasteImport v-if="active === 'paste' && !editing" ref="paste" @done="onImported" />
    <NodeManualForm v-else ref="manual" :node="node" @saved="n => emit('saved', n)" />

    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <template v-if="active === 'paste' && !editing">
        <a-button type="primary" :disabled="!paste?.count" :loading="paste?.busy" @click="paste?.submit()">
          导入 {{ paste?.count ?? 0 }} 个节点
        </a-button>
      </template>
      <template v-else>
        <a-button :loading="manual?.saving" @click="saveManual(false)">
          保存
        </a-button>
        <a-button type="primary" :loading="manual?.saving" @click="saveManual(true)">
          测试并保存
        </a-button>
      </template>
    </template>
  </ResponsiveDialog>
</template>
