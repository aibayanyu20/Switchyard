<script setup lang="ts">
import type { Device, StatusResponse } from '@/api/types'
import type { StepKey } from './onboarding'
import { ApiOutlined, CloudServerOutlined, DesktopOutlined, ImportOutlined, PlusOutlined, SafetyCertificateOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref, watch } from 'vue'
import { useOnboardingStore } from '@/stores/onboarding'
import { checklistSteps, currentStep } from './onboarding'
import PublicHostPicker from './PublicHostPicker.vue'

/** 快速开始: four guided steps from zero to a working VM proxy. */
const props = defineProps<{ status: StatusResponse, devices: Device[] }>()
const emit = defineEmits<{ addDevice: [] }>()

const store = useOnboardingStore()
const { checked, skipNodes } = storeToRefs(store)

const steps = computed(() => checklistSteps({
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

const TITLES: Record<StepKey, string> = {
  host: '设置服务器地址',
  node: '添加节点',
  device: '添加设备',
  check: '在 VM 上配置并检测',
}
const ICONS = { host: CloudServerOutlined, node: ApiOutlined, device: DesktopOutlined, check: SafetyCertificateOutlined }

const items = computed(() => steps.value.map((s, i) => ({
  title: TITLES[s.key],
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

    <p class="mt-0 mb-4 color-ant-text-secondary text-[13.5px]">
      <template v-if="isFresh">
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
            每台 VM 算一个“设备”，有自己的用户名和密码。向导会帮你选好“哪些网站走代理”，全程点选即可。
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
            打开设备的“接入教程”，按你的系统（Linux / macOS / Windows）复制命令到 VM 上执行，然后点“检测连接”，看到出口 IP 就说明成功了。
          </p>
          <template v-if="newest">
            <a-space wrap>
              <router-link :to="{ name: 'device', params: { id: newest.id }, hash: '#connect' }">
                <a-button :type="steps[3].done ? 'default' : 'primary'">
                  打开「{{ newest.name }}」的接入教程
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
