<script setup lang="ts">
import type { Device, StatusResponse } from '@/api/types'
import type { OnboardingMode, StepKey } from './onboarding'
import { ApartmentOutlined, ApiOutlined, CloudServerOutlined, DesktopOutlined, ImportOutlined, PlusOutlined, SafetyCertificateOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted, ref, watch } from 'vue'
import { useGatewayStore } from '@/stores/gateway'
import { useOnboardingStore } from '@/stores/onboarding'
import { checklistSteps, currentStep } from './onboarding'
import PublicHostPicker from './PublicHostPicker.vue'

/** 快速开始: four guided steps from zero to a working VM proxy. */
const props = defineProps<{ status: StatusResponse, devices: Device[] }>()
const emit = defineEmits<{ addDevice: [] }>()

const store = useOnboardingStore()
const { checked, skipNodes, mode } = storeToRefs(store)
const gateway = useGatewayStore()
onMounted(() => void gateway.ensure())

const gw = computed(() => props.status.gateway)
const modeOptions = computed(() => [
  { label: gateway.unsupportedOs ? '旁路由（本机不支持）' : '旁路由（推荐）', value: 'gateway', disabled: !gw.value },
  { label: '代理账号', value: 'proxy' },
])
const enabling = ref(false)
async function enableGateway() {
  enabling.value = true
  try {
    await gateway.setEnabled(true)
  }
  catch {}
  finally {
    enabling.value = false
  }
}

const steps = computed(() => checklistSteps({
  mode: mode.value,
  gatewayActive: !!gw.value?.active,
  publicHost: props.status.proxy.publicHost,
  nodes: props.status.counts.nodes,
  devices: props.status.counts.devices,
  checked: checked.value,
  skipNodes: skipNodes.value,
}))
const firstOpen = computed(() => currentStep(steps.value))
const doneCount = computed(() => steps.value.filter(s => s.done).length)

/** step whose panel is shown; follows progress unless the user clicked another one */
const selected = ref(Math.max(firstOpen.value, 0))
watch(firstOpen, (v) => {
  if (v >= 0)
    selected.value = v
})
const selectedKey = computed<StepKey>(() => steps.value[selected.value]?.key ?? 'host')

const TITLES = computed<Record<StepKey, string>>(() => ({
  host: '设置服务器地址',
  gateway: '开启旁路由',
  node: '添加节点',
  device: '添加设备',
  check: mode.value === 'gateway' ? '改设备网关并检测' : '在 VM 上配置并检测',
}))
const ICONS = { host: CloudServerOutlined, gateway: ApartmentOutlined, node: ApiOutlined, device: DesktopOutlined, check: SafetyCertificateOutlined }

const items = computed(() => steps.value.map((s, i) => ({
  title: TITLES.value[s.key],
  status: s.done ? 'finish' as const : i === firstOpen.value ? 'process' as const : 'wait' as const,
  subTitle: s.skipped ? '已跳过' : undefined,
})))

const newest = computed(() => props.devices.reduce<Device | null>((a, d) => (!a || d.id > a.id ? d : a), null))
const editingHost = ref(false)
const isFresh = computed(() => props.status.counts.nodes === 0 && props.status.counts.devices === 0)
</script>

<template>
  <a-card variant="borderless" class="sy-quickstart">
    <template #title>
      <div class="flex items-center gap-2">
        <span>快速开始</span>
        <a-tag :bordered="false" color="blue">
          {{ doneCount }} / {{ steps.length }}
        </a-tag>
      </div>
    </template>
    <template #extra>
      <a-button size="small" type="text" @click="store.dismiss()">
        不再显示
      </a-button>
    </template>

    <div class="flex flex-wrap items-center gap-2 mb-3">
      <span class="text-[13px] color-ant-text-secondary">设备怎么接入：</span>
      <a-segmented size="small" :value="mode" :options="modeOptions" @change="(v: unknown) => store.setMode(v as OnboardingMode)" />
    </div>
    <p class="mt-0 mb-4 color-ant-text-secondary text-[13.5px]">
      <template v-if="isFresh && mode === 'gateway'">
        欢迎使用 Switchyard！旁路由模式下设备上不用装任何东西：开启旁路由、添加设备，再把设备的网关和 DNS 改成本服务器，就能按规则分流。
      </template>
      <template v-else-if="isFresh">
        欢迎使用 Switchyard！跟着下面 4 步走，几分钟就能让你的虚拟机（VM）通过代理上网，不需要懂 sing-box 或规则语法。
      </template>
      <template v-else>
        还差 {{ steps.length - doneCount }} 步就能用了。点上面的步骤可以查看或修改。
      </template>
    </p>

    <a-steps :current="selected" :items="items" size="small" class="mb-5" @change="(v: number) => (selected = v)" />

    <div class="sy-qs-panel">
      <div class="sy-qs-icon">
        <component :is="ICONS[selectedKey]" />
      </div>
      <div class="min-w-0 flex-1">
        <h4 class="m-0 mb-1 text-[15px] font-600">
          第 {{ selected + 1 }} 步：{{ TITLES[selectedKey] }}
        </h4>

        <!-- 1. server address -->
        <template v-if="selectedKey === 'host'">
          <p class="sy-qs-desc">
            你的 VM 要通过这个地址连到本服务器。选一个 VM 能访问到的地址：VM 和服务器在同一局域网时选“内网”地址，跨公网才选“公网”地址。
          </p>
          <div v-if="steps[0].done && !editingHost" class="flex flex-wrap items-center gap-2">
            <span>已设置为 <code class="mono">{{ status.proxy.publicHost }}</code>，代理端口 <code class="mono">{{ status.proxy.port }}</code>。</span>
            <a-button size="small" @click="editingHost = true">
              修改
            </a-button>
          </div>
          <PublicHostPicker v-else :initial="status.proxy.publicHost" :cancellable="steps[0].done" @saved="editingHost = false" @cancel="editingHost = false" />
        </template>

        <!-- 1'. gateway mode -->
        <template v-else-if="selectedKey === 'gateway'">
          <p class="sy-qs-desc">
            旁路由让本服务器充当局域网里的“第二个路由器”：设备把网关和 DNS 指向它，流量就会自动按规则分流。需要服务器是 Linux 并有管理员权限。
          </p>
          <div v-if="gw?.active" class="flex flex-wrap items-center gap-2">
            <span class="color-ant-success">旁路由已在运行</span>
            <span v-if="gw.serverIp">设备的网关和 DNS 填 <code class="mono">{{ gw.serverIp }}</code></span>
          </div>
          <template v-else>
            <div v-if="gw?.enabled" class="text-[13px] color-ant-warning mb-2 break-all">
              已开启但没生效：{{ gw.error || '主机检查未通过' }}
            </div>
            <div v-else-if="gateway.unsupportedOs" class="text-[13px] color-ant-error mb-2">
              这台服务器不是 Linux，不能当旁路由。可以在上面切换到「代理账号」方式。
            </div>
            <a-space wrap>
              <a-button v-if="!gw?.enabled" type="primary" :loading="enabling" :disabled="gateway.unsupportedOs" @click="enableGateway">
                开启旁路由
              </a-button>
              <router-link :to="{ name: 'gateway' }">
                <a-button>{{ gw?.enabled ? '查看主机检查和修复方法' : '先看看主机检查' }}</a-button>
              </router-link>
            </a-space>
          </template>
        </template>

        <!-- 2. nodes -->
        <template v-else-if="selectedKey === 'node'">
          <p class="sy-qs-desc">
            “节点”就是你的上游代理（机场订阅或自建服务器）。把订阅链接或 vless:// 、ss:// 这类分享链接粘贴进来就能导入，系统会自动识别。
          </p>
          <div v-if="status.counts.nodes > 0" class="mb-2">
            已有 <b>{{ status.counts.nodes }}</b> 个节点（启用 {{ status.counts.nodesEnabled }} 个）。
          </div>
          <a-space wrap>
            <router-link to="/nodes?import=1">
              <a-button :type="status.counts.nodes > 0 ? 'default' : 'primary'">
                <template #icon>
                  <ImportOutlined />
                </template>
                {{ status.counts.nodes > 0 ? '导入更多节点' : '导入节点' }}
              </a-button>
            </router-link>
            <a-button v-if="status.counts.nodes === 0 && !skipNodes" type="link" @click="skipNodes = true">
              暂时没有节点，先跳过（设备可以先全部直连）
            </a-button>
            <a-button v-if="status.counts.nodes === 0 && skipNodes" type="link" @click="skipNodes = false">
              撤销跳过
            </a-button>
          </a-space>
        </template>

        <!-- 3. device -->
        <template v-else-if="selectedKey === 'device'">
          <p class="sy-qs-desc">
            <template v-if="mode === 'gateway'">
              每台手机、电脑、电视算一个“设备”，按它的局域网 IP 识别。网关已经指向本服务器的设备会出现在「发现的设备」里，点一下就能添加。
            </template>
            <template v-else>
              每台 VM 算一个“设备”，有自己的用户名和密码。向导会帮你选好“哪些网站走代理”，全程点选即可。
            </template>
          </p>
          <div v-if="status.counts.devices > 0" class="mb-2">
            已有 <b>{{ status.counts.devices }}</b> 台设备。
          </div>
          <a-button :type="status.counts.devices > 0 ? 'default' : 'primary'" @click="emit('addDevice')">
            <template #icon>
              <PlusOutlined />
            </template>
            {{ status.counts.devices > 0 ? '再添加一台' : '添加设备' }}
          </a-button>
        </template>

        <!-- 4. configure VM + check -->
        <template v-else>
          <p class="sy-qs-desc">
            <template v-if="mode === 'gateway'">
              在设备上把网关和 DNS 改成 <code class="mono">{{ gw?.serverIp || gateway.serverIp || '服务器 IP' }}</code>（教程里有各系统和主路由的步骤），打开任意网页后点“检测”，看到“最近收到了流量”就成功了。
            </template>
            <template v-else>
              打开设备的“接入教程”，按你的系统（Linux / macOS / Windows）复制命令到 VM 上执行，然后点“检测连接”，看到出口 IP 就说明成功了。
            </template>
          </p>
          <template v-if="newest">
            <a-space wrap>
              <router-link :to="{ name: 'device', params: { id: newest.id }, hash: '#connect' }">
                <a-button :type="steps[3].done ? 'default' : 'primary'" class="h-auto! max-w-full whitespace-normal! text-left">
                  打开「{{ newest.name }}」的{{ newest.access === 'gateway' ? '网关设置教程' : '接入教程' }}
                </a-button>
              </router-link>
              <span v-if="steps[3].done" class="color-ant-success text-[13px]">已检测成功</span>
            </a-space>
          </template>
          <div v-else class="color-ant-text-tertiary text-[13px]">
            先完成第 3 步添加一台设备。
          </div>
        </template>
      </div>
    </div>
  </a-card>
</template>

<style scoped>
.sy-qs-panel {
  display: flex;
  gap: 14px;
  padding: 16px;
  border-radius: 10px;
  background: var(--sy-sunken);
  border: 1px solid var(--sy-line);
}
.sy-qs-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  border-radius: 8px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 18px;
}
.sy-qs-desc {
  margin: 0 0 12px;
  font-size: 13px;
  line-height: 1.6;
  color: var(--sy-muted);
}
</style>
