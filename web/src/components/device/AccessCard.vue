<script setup lang="ts">
import type { Device } from '@/api/types'
import { EyeInvisibleOutlined, EyeOutlined, ReloadOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useStatusStore } from '@/stores/status'
import { connectionStrings, proxyHost } from '@/utils/device'
import { confirm } from '@/utils/feedback'

/** 代理账号: address / user / password (masked) and the two proxy URLs, all copyable. */
const props = defineProps<{ device: Device, regenerating: boolean }>()
const emit = defineEmits<{ regenerate: [] }>()

const { status } = storeToRefs(useStatusStore())
const showPassword = ref(false)

const host = computed(() => proxyHost(status.value?.proxy.publicHost, status.value?.proxy.listen, window.location.hostname))
const noPublicHost = computed(() => !!status.value && !status.value.proxy.publicHost)
const port = computed(() => status.value?.proxy.port ?? 1080)
const MASK = '••••••••'

const real = computed(() => connectionStrings(host.value, port.value, props.device.username, props.device.password))
/** same strings with the password masked, for display only */
const shown = computed(() => {
  if (showPassword.value)
    return real.value
  const s = connectionStrings(host.value, port.value, props.device.username, '\u0000')
  const mask = (x: string) => x.replace('%00', MASK)
  return { ...s, socks: mask(s.socks), http: mask(s.http) }
})
const httpFirst = computed(() => props.device.access === 'http')

async function regenerate() {
  const ok = await confirm({
    title: '重置这台设备的密码？',
    content: '旧密码会立即失效，设备上的代理设置要换成新密码。',
    okText: '重置密码',
    danger: true,
  })
  if (ok)
    emit('regenerate')
}
</script>

<template>
  <SectionCard title="代理账号" description="在设备或软件里填这些，SOCKS5 和 HTTP 用同一个端口">
    <template #extra>
      <a-button size="small" type="text" @click="showPassword = !showPassword">
        <template #icon>
          <EyeInvisibleOutlined v-if="showPassword" />
          <EyeOutlined v-else />
        </template>
        {{ showPassword ? '隐藏' : '显示' }}
      </a-button>
      <a-button size="small" type="text" :loading="regenerating" @click="regenerate">
        <template #icon>
          <ReloadOutlined />
        </template>
        重置密码
      </a-button>
    </template>
    <a-alert v-if="noPublicHost" type="warning" show-icon class="mb-3">
      <template #title>
        还没确认服务器地址，暂时用了 {{ host }}，设备可能连不上。
        <RouterLink :to="{ path: '/system', query: { tab: 'general', focus: 'publicHost' } }">
          去确认
        </RouterLink>
      </template>
    </a-alert>
    <div class="sy-ac">
      <CopyField label="地址" :value="real.endpoint" />
      <CopyField label="用户名" :value="device.username" />
      <CopyField label="密码" :value="device.password" :display="showPassword ? device.password : MASK" />
      <CopyField v-if="!httpFirst" label="SOCKS5" :value="real.socks" :display="shown.socks" />
      <CopyField label="HTTP" :value="real.http" :display="shown.http" />
      <CopyField v-if="httpFirst" label="SOCKS5" :value="real.socks" :display="shown.socks" />
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-ac {
  display: grid;
  gap: 8px;
}
</style>
