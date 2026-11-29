<script setup lang="ts">
import { CheckCircleFilled, LoadingOutlined, WarningFilled } from '@antdv-next/icons'
import { computed, onMounted } from 'vue'
import { useDeviceActivity } from '@/composables/useDeviceActivity'
import { useNow } from '@/composables/useNow'
import { useGatewayStore } from '@/stores/gateway'
import { relativeTime } from '@/utils/cards'
import { gatewayTraffic } from '@/utils/gateway'

/** Live "等待这台设备的流量…" indicator for a 旁路由 device; turns green once traffic is captured. */
const props = defineProps<{ username: string }>()

const gateway = useGatewayStore()
const activity = useDeviceActivity(4000)
const now = useNow(4000)

const act = computed(() => activity.of(props.username))
const state = computed(() => gatewayTraffic(act.value, now.value))
const active = computed(() => activity.data.value?.gatewayActive ?? gateway.status?.active ?? false)
const enabled = computed(() => gateway.status?.enabled ?? gateway.settings?.enabled ?? false)
onMounted(() => void gateway.ensure())

async function enable() {
  try {
    await gateway.setEnabled(true)
  }
  catch {}
}
</script>

<template>
  <div class="sy-tw" :class="`sy-tw-${!active ? 'off' : state === 'waiting' ? 'wait' : 'ok'}`" role="status" aria-live="polite">
    <template v-if="!active">
      <WarningFilled class="sy-tw-icon" />
      <div class="min-w-0 flex-1">
        <div class="font-500">
          {{ enabled ? '旁路由已开启，但还没生效' : '旁路由模式还没开启' }}
        </div>
        <div class="text-[12.5px] color-ant-text-secondary leading-relaxed">
          {{ gateway.unsupportedOs
            ? '旁路由只能在 Linux 主机上运行，当前服务器不是 Linux，这台设备请改用代理账号接入。'
            : enabled ? (gateway.status?.error || '主机检查没有通过，按「旁路由」页的提示修复后会自动生效。') : '开启后，网关指向本服务器的设备才会被识别和分流。' }}
        </div>
        <a-space class="mt-2" wrap>
          <a-button v-if="!enabled && !gateway.unsupportedOs" size="small" type="primary" :loading="gateway.saving" @click="enable">
            现在开启旁路由
          </a-button>
          <RouterLink :to="{ name: 'gateway' }" target="_blank">
            <a-button size="small">
              查看主机检查
            </a-button>
          </RouterLink>
        </a-space>
      </div>
    </template>
    <template v-else-if="state === 'waiting'">
      <LoadingOutlined class="sy-tw-icon" spin />
      <div class="min-w-0">
        <div class="font-500">
          等待这台设备的流量…
        </div>
        <div class="text-[12.5px] color-ant-text-secondary leading-relaxed">
          按下面的教程改好网关和 DNS 后，在设备上随便打开一个网页，这里会自动变绿（每几秒刷新一次）。
        </div>
      </div>
    </template>
    <template v-else>
      <CheckCircleFilled class="sy-tw-icon" />
      <div class="min-w-0">
        <div class="font-500">
          已收到这台设备的流量，分流正在生效
        </div>
        <div class="text-[12.5px] color-ant-text-secondary">
          <template v-if="act?.sourceIp">
            来自 <span class="mono">{{ act.sourceIp }}</span> ·
          </template>
          <template v-if="(act?.gatewayConnections ?? 0) > 0">
            当前 {{ act?.gatewayConnections }} 个连接
          </template>
          <template v-else>
            {{ relativeTime(act?.gatewayLastSeen, now) }}有流量
          </template>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.sy-tw {
  display: flex;
  gap: 12px;
  align-items: flex-start;
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid var(--sy-line);
  background: var(--sy-sunken);
  font-size: 13.5px;
}
.sy-tw-icon {
  font-size: 20px;
  margin-top: 1px;
  flex: none;
}
.sy-tw-wait .sy-tw-icon {
  color: var(--sy-accent);
}
.sy-tw-ok {
  border-color: var(--sy-ok);
  background: var(--sy-ok-soft);
}
.sy-tw-ok .sy-tw-icon {
  color: var(--sy-ok);
}
.sy-tw-off {
  border-color: var(--sy-warn);
  background: var(--sy-warn-soft);
}
.sy-tw-off .sy-tw-icon {
  color: var(--sy-warn);
}
</style>
