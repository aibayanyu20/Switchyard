<script setup lang="ts">
import type { Device } from '@/api/types'
import { EyeInvisibleOutlined, EyeOutlined, ReloadOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import { useStatusStore } from '@/stores/status'
import { connectionStrings, proxyHost } from '@/utils/device'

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
  return { endpoint: s.endpoint, socks: mask(s.socks), http: mask(s.http), exportCmd: mask(s.exportCmd), curlCmd: mask(s.curlCmd) }
})
function scrollToGuide() {
  document.getElementById('connect')?.scrollIntoView({ behavior: 'smooth', block: 'start' })
}
const primary = computed(() => props.device.access === 'http' ? 'http' : 'socks')
</script>

<template>
  <a-card title="接入方式" variant="borderless">
    <template #extra>
      <a-space :size="4">
        <a-button size="small" type="text" @click="showPassword = !showPassword">
          <template #icon>
            <EyeInvisibleOutlined v-if="showPassword" />
            <EyeOutlined v-else />
          </template>
          {{ showPassword ? '隐藏密码' : '显示密码' }}
        </a-button>
        <a-popconfirm title="重新生成密码？" description="旧密码会立即失效，设备需更新配置。" ok-text="重新生成" @confirm="emit('regenerate')">
          <a-button size="small" type="text" :loading="regenerating">
            <template #icon>
              <ReloadOutlined />
            </template>
            重置密码
          </a-button>
        </a-popconfirm>
      </a-space>
    </template>
    <a-alert v-if="noPublicHost" type="warning" show-icon class="mb-3">
      <template #title>
        还没设置服务器地址，连接串暂用 {{ host }}，VM 可能连不上。<RouterLink to="/system">去设置</RouterLink>
      </template>
    </a-alert>
    <div class="grid gap-2">
      <CopyField label="地址" :value="real.endpoint" />
      <CopyField label="用户名" :value="device.username" />
      <CopyField label="密码" :value="device.password" :display="showPassword ? device.password : MASK" />
      <a-divider class="my-2!" />
      <template v-if="primary === 'socks'">
        <CopyField label="SOCKS5" :value="real.socks" :display="shown.socks" />
        <CopyField label="HTTP" :value="real.http" :display="shown.http" />
      </template>
      <template v-else>
        <CopyField label="HTTP" :value="real.http" :display="shown.http" />
        <CopyField label="SOCKS5" :value="real.socks" :display="shown.socks" />
      </template>
      <CopyField label="环境变量" :value="real.exportCmd" :display="shown.exportCmd" />
      <CopyField label="测试" :value="real.curlCmd" :display="shown.curlCmd" />
    </div>
    <div class="text-[12px] color-ant-text-tertiary mt-3">
      SOCKS5 与 HTTP 共用同一端口；socks5h 表示由代理端解析域名，分流规则才能按域名匹配。
    </div>
    <a-button type="link" size="small" class="px-0! mt-1 h-auto! whitespace-normal! text-left" @click="scrollToGuide">
      不知道怎么用？看分系统的详细接入教程 ↓
    </a-button>
  </a-card>
</template>
