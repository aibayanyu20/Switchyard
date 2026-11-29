<script setup lang="ts">
import type { OnboardingMode } from '@/components/onboarding/onboarding'
import type { ChoiceValue } from '@/components/ui/choice'
import { ApartmentOutlined, KeyOutlined } from '@antdv-next/icons'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'

/** 添加设备 ①「怎么接入」: 改网关（旁路由） or 代理账号. */
const props = defineProps<{
  /** why 旁路由 can't be used here ('' = it can) */
  gatewayReason: string
}>()
const model = defineModel<OnboardingMode>({ required: true })
const emit = defineEmits<{ pick: [mode: OnboardingMode] }>()

function onChange(v: ChoiceValue) {
  model.value = v as OnboardingMode
  emit('pick', v as OnboardingMode)
}
</script>

<template>
  <div class="sy-stack">
    <p class="text-body sy-wa-lead">
      这台设备要怎么连到 Switchyard？
    </p>
    <ChoiceCardGroup :model-value="model" aria-label="怎么接入" :columns="2" @change="onChange">
      <ChoiceCard
        value="gateway"
        title="改网关（旁路由）"
        :badge="props.gatewayReason ? undefined : '推荐'"
        :icon="ApartmentOutlined"
        description="手机、电视、游戏机改一下网关就能用，不用装软件。"
        :disabled="!!props.gatewayReason"
        :disabled-reason="props.gatewayReason"
      />
      <ChoiceCard
        value="proxy"
        title="代理账号"
        :badge="props.gatewayReason ? '推荐' : undefined"
        :icon="KeyOutlined"
        description="给电脑、虚拟机或某个软件填一个代理地址。"
      />
    </ChoiceCardGroup>
  </div>
</template>

<style scoped>
.sy-wa-lead {
  margin: 0;
  color: var(--sy-muted);
}
</style>
