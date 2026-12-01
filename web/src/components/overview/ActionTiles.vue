<script setup lang="ts">
import { GlobalOutlined, LaptopOutlined, NodeIndexOutlined, ThunderboltOutlined } from '@antdv-next/icons'
import { ref } from 'vue'
import { nodesApi } from '@/api'
import ActionTile from '@/components/ui/ActionTile.vue'
import { useNodesStore } from '@/stores/nodes'
import { useUiStore } from '@/stores/ui'
import { feedback } from '@/utils/feedback'

/** 首页 shortcuts once the getting-started card is done: 添加设备 / 导入节点 / 全部测速 / 配置拓扑. */
const ui = useUiStore()
const nodesStore = useNodesStore()
const testing = ref(false)

async function testAll() {
  if (testing.value)
    return
  if (!nodesStore.nodes.length) {
    ui.openAddNode('paste')
    return
  }
  testing.value = true
  const hide = feedback.message.loading('正在测速…', 0)
  try {
    const res = await nodesApi.latency()
    const results = res.results ?? []
    nodesStore.applyLatency(results)
    const ok = results.filter(r => r.latencyMs >= 0).length
    feedback.message.success(`测速完成：${ok} 个可用，${results.length - ok} 个超时`)
  }
  catch {}
  finally {
    hide()
    testing.value = false
  }
}
</script>

<template>
  <div class="sy-tiles">
    <ActionTile :icon="LaptopOutlined" title="添加设备" desc="手机、电脑、电视都行" @click="ui.openAddDevice()" />
    <ActionTile :icon="GlobalOutlined" title="导入节点" desc="粘贴订阅或分享链接" @click="ui.openAddNode('paste')" />
    <ActionTile :icon="ThunderboltOutlined" :title="testing ? '正在测速…' : '全部测速'" desc="看看哪些节点最快" @click="testAll" />
    <ActionTile :icon="NodeIndexOutlined" title="配置拓扑" desc="流量怎么走，有没有风险" :to="{ name: 'topology' }" />
  </div>
</template>

<style scoped>
.sy-tiles {
  display: grid;
  gap: 12px;
  grid-template-columns: repeat(auto-fill, minmax(min(100%, 220px), 1fr));
}
</style>
