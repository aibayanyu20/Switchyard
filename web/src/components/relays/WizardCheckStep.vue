<script setup lang="ts">
import type { RelayProbeOk } from '@/api/types'
import { SafetyCertificateOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useClipboard } from '@/composables/useClipboard'
import { clockSkewText, firewallLabel, formatFingerprint, privilegeLabel, RELAY_SINGBOX_VERSION } from '@/utils/relay'

/** Step 2 of 添加中转机: fingerprint + system check result. */
const props = withDefaults(defineProps<{
  probe: RelayProbeOk
  /** v0.9 exit-only server: no 中转端口 row */
  hideRelayPort?: boolean
  /** v0.9: another record of this panel already uses this host (its name) */
  knownAs?: string
}>(), { hideRelayPort: false, knownAs: '' })
const { copy } = useClipboard()

const sys = computed(() => props.probe.system)
const pinned = RELAY_SINGBOX_VERSION
const installed = computed(() => {
  const v = sys.value.installedVersion
  if (!v)
    return '未安装'
  if (v === 'unknown')
    return '已安装（版本未知，将覆盖）'
  return v === pinned ? `sing-box ${v}（已是最新）` : `sing-box ${v}（将升级）`
})
</script>

<template>
  <div class="grid gap-4">
    <div class="sy-fp">
      <div class="sy-row font-600 text-body">
        <SafetyCertificateOutlined class="text-sy-accent" />
        {{ probe.trusted ? '服务器指纹与之前一致' : knownAs ? `「${knownAs}」用的也是这台服务器，请确认指纹：` : '第一次连接这台服务器，请确认指纹：' }}
      </div>
      <div class="sy-row mt-2 min-w-0">
        <code class="mono sy-break flex-1">{{ formatFingerprint(probe.fingerprint) }}</code>
        <a-button size="small" type="text" @click="copy(probe.fingerprint, '指纹')">
          复制
        </a-button>
      </div>
      <div v-if="!probe.trusted" class="text-caption text-sy-faint mt-1.5">
        不确定的话直接点「是我的服务器，继续」；以后指纹变了会提醒你。
      </div>
    </div>

    <a-alert v-if="probe.blockers.length" type="error" show-icon title="这台服务器暂时不能自动部署">
      <template #description>
        <ul class="m-0 pl-4 grid gap-1">
          <li v-for="b in probe.blockers" :key="b.code">
            {{ b.message }}
          </li>
        </ul>
      </template>
    </a-alert>
    <a-alert v-if="probe.warnings.length" type="warning" show-icon title="请留意">
      <template #description>
        <ul class="m-0 pl-4 grid gap-1">
          <li v-for="w in probe.warnings" :key="w.code">
            {{ w.message }}
          </li>
        </ul>
      </template>
    </a-alert>

    <a-descriptions :column="{ xs: 1, sm: 2 }" size="small" bordered>
      <a-descriptions-item label="系统">
        {{ sys.osPretty || sys.os || '—' }}
      </a-descriptions-item>
      <a-descriptions-item label="架构">
        <span class="mono">{{ sys.arch || '—' }}</span>
        <span v-if="sys.rawArch && sys.rawArch !== sys.arch" class="color-ant-text-tertiary mono">（{{ sys.rawArch }}）</span>
      </a-descriptions-item>
      <a-descriptions-item label="systemd">
        <span :class="sys.systemd ? 'color-ant-success' : 'color-ant-error'">{{ sys.systemd ? '有' : '没有' }}</span>
      </a-descriptions-item>
      <a-descriptions-item label="权限">
        {{ privilegeLabel(sys.privilege) }}
      </a-descriptions-item>
      <a-descriptions-item label="磁盘">
        {{ sys.freeMb >= 1024 ? `${(sys.freeMb / 1024).toFixed(1)} GB` : `${sys.freeMb} MB` }} 可用
      </a-descriptions-item>
      <a-descriptions-item label="系统防火墙">
        {{ firewallLabel(sys.firewall) }}
      </a-descriptions-item>
      <a-descriptions-item label="时间差">
        <span :class="Math.abs(sys.clockSkewSec) > 30 ? 'color-ant-warning' : ''">{{ clockSkewText(sys.clockSkewSec) }}</span>
      </a-descriptions-item>
      <a-descriptions-item label="已安装">
        {{ installed }}
      </a-descriptions-item>
      <a-descriptions-item v-if="!hideRelayPort" label="中转端口">
        <span class="mono">{{ sys.port || '随机' }}</span>
        <span v-if="sys.portBusy" class="color-ant-warning">（已被占用，部署时会换一个）</span>
      </a-descriptions-item>
      <a-descriptions-item label="IPv6">
        {{ sys.ipv6 ? '有' : '没有' }}
      </a-descriptions-item>
    </a-descriptions>
    <slot />
  </div>
</template>

<style scoped>
.sy-fp {
  padding: 12px 16px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-sunken);
}
</style>
