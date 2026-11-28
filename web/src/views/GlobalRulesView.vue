<script setup lang="ts">
import type { Rule } from '@/api/types'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import RuleEditor from '@/components/device/RuleEditor.vue'
import MergeOrder from '@/components/rules/MergeOrder.vue'
import { useAction } from '@/composables/useAsync'
import { useDevicesStore } from '@/stores/devices'
import { useGlobalRulesStore } from '@/stores/globalRules'
import { useNodesStore } from '@/stores/nodes'
import { inheritsGlobal } from '@/utils/layers'

const globalStore = useGlobalRulesStore()
const devicesStore = useDevicesStore()
const nodesStore = useNodesStore()
const { rules, loaded, loading, error } = storeToRefs(globalStore)

onMounted(() => {
  void globalStore.load()
  void devicesStore.load()
  void nodesStore.ensure()
})

const dirty = ref(false)
const saveAction = useAction(async (next: Rule[]) => {
  await globalStore.save(next)
})

const optedOut = computed(() => devicesStore.devices.filter(d => !inheritsGlobal(d)))
const inheriting = computed(() => devicesStore.devices.length - optedOut.value.length)

onBeforeRouteLeave(() => {
  if (dirty.value)
    return window.confirm('全局规则有未保存的修改，确定离开？')
  return true
})
</script>

<template>
  <div class="page-head">
    <h2 class="page-title">
      全局规则
    </h2>
    <span class="page-sub">写一次，所有设备都生效，比如「去广告」「局域网直连」</span>
  </div>
  <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_360px]">
    <div class="grid gap-4 content-start min-w-0">
      <a-card v-if="!loaded && error && !loading" variant="borderless">
        <a-result status="warning" title="全局规则加载失败" sub-title="请检查网络或服务状态后重试。">
          <template #extra>
            <a-button type="primary" @click="globalStore.load()">
              重试
            </a-button>
          </template>
        </a-result>
      </a-card>
      <a-skeleton v-else-if="!loaded" active />
      <RuleEditor
        v-else
        context="global"
        :rules="rules"
        :saving="saveAction.pending.value"
        @save="saveAction.exec"
        @dirty-change="v => (dirty = v)"
      />
    </div>
    <div class="grid gap-4 content-start min-w-0">
      <a-card title="规则怎么合并" variant="borderless">
        <MergeOrder current="global" />
      </a-card>
      <a-card title="哪些设备会用到" variant="borderless">
        <div class="text-[13px] mb-2">
          {{ inheriting }} 台设备继承了全局规则<template v-if="optedOut.length">
            ，{{ optedOut.length }} 台没有继承：
          </template>
          <template v-else>
            。
          </template>
        </div>
        <div v-if="optedOut.length" class="flex flex-wrap gap-1.5">
          <router-link v-for="d in optedOut" :key="d.id" :to="{ name: 'device', params: { id: d.id } }" class="sy-chip sy-chip-plain">
            {{ d.name }}
          </router-link>
        </div>
        <div class="text-[12px] color-ant-text-tertiary mt-2">
          在设备详情页的「继承规则」里可以单独关闭或打开。
        </div>
      </a-card>
    </div>
  </div>
</template>
