<script setup lang="ts">
import type { Device } from '@/api/types'
import { EditOutlined } from '@antdv-next/icons'
import OutboundTag from '@/components/common/OutboundTag.vue'
import { formatTime } from '@/utils/format'
import { accessLabel, identifiersText, isGatewayIdentified } from '@/utils/gateway'

defineProps<{ device: Device, toggling: boolean }>()
const emit = defineEmits<{ edit: [], toggle: [enabled: boolean] }>()
</script>

<template>
  <a-card variant="borderless">
    <div class="flex flex-wrap items-start gap-x-8 gap-y-4">
      <div class="min-w-[200px] flex-1">
        <div class="flex items-center gap-2">
          <h2 class="text-xl font-600 m-0 color-ant-text-heading">
            {{ device.name }}
          </h2>
          <a-tag v-if="!device.enabled" :bordered="false">
            已停用
          </a-tag>
          <a-button type="text" size="small" aria-label="编辑设备" @click="emit('edit')">
            <template #icon>
              <EditOutlined />
            </template>
          </a-button>
        </div>
        <div class="text-[13px] color-ant-text-tertiary mt-1">
          {{ device.note || '无备注' }} · 更新于 {{ formatTime(device.updatedAt) }}
        </div>
      </div>
      <dl class="sy-facts">
        <div>
          <dt>接入</dt>
          <dd>{{ accessLabel(device.access) }}<span v-if="device.access !== 'gateway' && isGatewayIdentified(device)" class="color-ant-text-tertiary">&nbsp;+ 旁路由</span></dd>
        </div>
        <div v-if="isGatewayIdentified(device)">
          <dt>识别地址</dt>
          <dd class="mono" :title="[...(device.sourceIps ?? []), ...(device.sourceMacs ?? [])].join('、')">
            {{ identifiersText(device) }}
          </dd>
        </div>
        <div v-if="device.access !== 'gateway'">
          <dt>用户名</dt>
          <dd class="mono">
            {{ device.username }}
          </dd>
        </div>
        <div>
          <dt>默认出口</dt>
          <dd><OutboundTag :value="device.defaultOutbound" /></dd>
        </div>
        <div>
          <dt>规则</dt>
          <dd>{{ device.rules?.length ?? 0 }} 条</dd>
        </div>
        <div>
          <dt>启用</dt>
          <dd>
            <a-switch size="small" :checked="device.enabled" :loading="toggling" aria-label="启用设备" @change="(v: unknown) => emit('toggle', !!v)" />
          </dd>
        </div>
      </dl>
    </div>
  </a-card>
</template>

<style scoped>
.sy-facts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 28px;
  margin: 0;
}
.sy-facts dt {
  font-size: 12px;
  color: var(--sy-faint);
  margin-bottom: 2px;
}
.sy-facts dd {
  margin: 0;
  font-size: 14px;
  min-height: 22px;
  display: flex;
  align-items: center;
}
</style>
