<script setup lang="ts">
import type { ExplainResult, OutboundRef, Rule } from '@/api/types'
import { computed, ref, toRef } from 'vue'
import { onBeforeRouteLeave } from 'vue-router'
import AccessCard from '@/components/device/AccessCard.vue'
import DefaultOutboundCard from '@/components/device/DefaultOutboundCard.vue'
import DeviceHeader from '@/components/device/DeviceHeader.vue'
import RuleEditor from '@/components/device/RuleEditor.vue'
import RuleTester from '@/components/device/RuleTester.vue'
import DeviceFormModal from '@/components/devices/DeviceFormModal.vue'
import { useAction } from '@/composables/useAsync'
import { useDevice } from '@/composables/useDevice'

const props = defineProps<{ id: number }>()
const { device, loading, notFound, set, update, saveRules, regeneratePassword } = useDevice(toRef(props, 'id'))

const editOpen = ref(false)
const rulesDirty = ref(false)
const explain = ref<ExplainResult | null>(null)

const toggleAction = useAction((enabled: boolean) => update({ enabled }))
const outboundAction = useAction((v: OutboundRef) => update({ defaultOutbound: v }))
const rulesAction = useAction(async (rules: Rule[]) => {
  await saveRules(rules)
  explain.value = null
})
const pwAction = useAction(regeneratePassword)

const highlight = computed(() => explain.value ? { matched: explain.value.ruleIndex, uncertain: explain.value.uncertain ?? [] } : null)

onBeforeRouteLeave(() => {
  if (rulesDirty.value)
    return window.confirm('分流规则有未保存的修改，确定离开？')
  return true
})
</script>

<template>
  <a-breadcrumb class="mb-3" :items="[{ title: '设备', href: '/devices' }, { title: device?.name ?? '…' }]">
    <template #itemRender="{ route: item }">
      <router-link v-if="item.href" :to="item.href">
        {{ item.title }}
      </router-link>
      <span v-else>{{ item.title }}</span>
    </template>
  </a-breadcrumb>

  <a-result v-if="notFound" status="404" title="设备不存在" sub-title="它可能已被删除。">
    <template #extra>
      <router-link :to="{ name: 'devices' }">
        <a-button type="primary">
          返回设备列表
        </a-button>
      </router-link>
    </template>
  </a-result>
  <a-skeleton v-else-if="!device && loading" active />
  <div v-else-if="device" class="grid gap-4">
    <DeviceHeader :device="device" :toggling="toggleAction.pending.value" @edit="editOpen = true" @toggle="toggleAction.exec" />
    <div class="grid gap-4 grid-cols-1 xl:grid-cols-[minmax(0,1fr)_420px]">
      <div class="grid gap-4 content-start min-w-0">
        <RuleEditor
          :rules="device.rules ?? []"
          :default-outbound="device.defaultOutbound"
          :saving="rulesAction.pending.value"
          :highlight="highlight"
          @save="rulesAction.exec"
          @dirty-change="v => (rulesDirty = v)"
        />
        <RuleTester :device-id="device.id" :dirty="rulesDirty" @result="r => (explain = r)" />
      </div>
      <div class="grid gap-4 content-start min-w-0">
        <AccessCard :device="device" :regenerating="pwAction.pending.value" @regenerate="pwAction.exec" />
        <DefaultOutboundCard :value="device.defaultOutbound" :saving="outboundAction.pending.value" @change="outboundAction.exec" />
      </div>
    </div>
    <DeviceFormModal v-model:open="editOpen" :device="device" @saved="set" />
  </div>
</template>
