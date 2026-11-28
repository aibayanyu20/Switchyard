<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import type { Settings } from '@/api/types'
import { computed, onMounted, reactive, ref, shallowRef } from 'vue'
import { settingsApi } from '@/api'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useAction } from '@/composables/useAsync'
import { useStatusStore } from '@/stores/status'

const emit = defineEmits<{ saved: [] }>()

const formRef = shallowRef<FormInstance>()
const model = reactive<Settings>({
  proxyListen: '',
  proxyPort: 1080,
  publicHost: '',
  dnsDirect: '',
  geositeUrl: '',
  geoipUrl: '',
  ruleSetDetour: 'direct',
  latencyTestUrl: '',
  logLevel: 'warn',
})
const original = ref('')
const loaded = ref(false)
const dirty = computed(() => loaded.value && JSON.stringify(model) !== original.value)

async function load() {
  const { settings } = await settingsApi.get()
  Object.assign(model, settings)
  original.value = JSON.stringify(model)
  loaded.value = true
}
onMounted(() => void load().catch(() => undefined))

const logLevels = ['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'panic'].map(v => ({ label: v, value: v }))

const rules = {
  proxyListen: [{ required: true, message: '请输入监听地址' }],
  proxyPort: [{ required: true, message: '请输入端口' }],
  dnsDirect: [{ required: true, message: '请输入 DNS' }],
  geositeUrl: [{ required: true, message: '必填' }, { pattern: /\{name\}/, message: '需包含 {name} 占位符' }],
  geoipUrl: [{ required: true, message: '必填' }, { pattern: /\{name\}/, message: '需包含 {name} 占位符' }],
  latencyTestUrl: [{ required: true, message: '必填' }, { type: 'url' as const, message: '请输入完整 URL' }],
}

const statusStore = useStatusStore()
const { pending, exec } = useAction(async () => {
  const { settings } = await settingsApi.save({ ...model })
  Object.assign(model, settings)
  original.value = JSON.stringify(model)
  void statusStore.load()
  emit('saved')
})

async function submit() {
  try {
    await formRef.value?.validate()
  }
  catch {
    return
  }
  await exec()
}

function reset() {
  Object.assign(model, JSON.parse(original.value) as Settings)
}
</script>

<template>
  <a-skeleton v-if="!loaded" active />
  <a-form v-else ref="formRef" layout="vertical" :model="model" :rules="rules" class="max-w-[760px]">
    <h3 class="text-[15px] font-600 mt-0 mb-3">
      代理入口
    </h3>
    <div class="grid grid-cols-1 sm:grid-cols-[1fr_160px] gap-x-4">
      <a-form-item name="proxyListen" label="监听地址" extra="sing-box mixed 入站（SOCKS5 + HTTP）监听的地址，0.0.0.0 表示所有网卡。">
        <a-input v-model:value="model.proxyListen" class="mono" />
      </a-form-item>
      <a-form-item name="proxyPort" label="端口">
        <a-input-number v-model:value="model.proxyPort" :min="1" :max="65535" class="w-full!" />
      </a-form-item>
    </div>
    <a-form-item name="publicHost" label="对外地址" extra="设备连接时使用的主机名或 IP，仅用于生成可复制的连接串，例如 192.168.10.2。">
      <a-input v-model:value="model.publicHost" class="mono" placeholder="192.168.10.2 或 proxy.example.com" />
    </a-form-item>

    <h3 class="text-[15px] font-600 mt-6 mb-3">
      DNS 与规则集
    </h3>
    <a-form-item name="dnsDirect" label="直连 DNS" extra="sing-box 自身解析节点域名与直连目标时使用。支持 223.5.5.5、udp://1.1.1.1、tls://1.1.1.1、https://1.1.1.1/dns-query。">
      <a-input v-model:value="model.dnsDirect" class="mono" />
    </a-form-item>
    <a-form-item name="geositeUrl" label="geosite 规则集地址" extra="{name} 会替换为规则集名称，例如 netflix、cn。">
      <a-input v-model:value="model.geositeUrl" class="mono" />
    </a-form-item>
    <a-form-item name="geoipUrl" label="geoip 规则集地址" extra="{name} 会替换为规则集名称，例如 cn、private。">
      <a-input v-model:value="model.geoipUrl" class="mono" />
    </a-form-item>
    <a-form-item name="ruleSetDetour" label="规则集下载出口" extra="下载 .srs 规则集文件时经过的出口；国内服务器访问 GitHub 困难时可选择一个节点。">
      <OutboundSelect v-model:value="model.ruleSetDetour" class="max-w-[360px]" />
    </a-form-item>

    <h3 class="text-[15px] font-600 mt-6 mb-3">
      其他
    </h3>
    <a-form-item name="latencyTestUrl" label="测速地址" extra="节点延迟测试请求的 URL，应返回 204 或小响应。">
      <a-input v-model:value="model.latencyTestUrl" class="mono" />
    </a-form-item>
    <a-form-item name="logLevel" label="sing-box 日志级别">
      <a-select v-model:value="model.logLevel" :options="logLevels" class="max-w-[200px]" />
    </a-form-item>

    <a-space>
      <a-button type="primary" :loading="pending" :disabled="!dirty" @click="submit">
        保存并应用
      </a-button>
      <a-button :disabled="!dirty" @click="reset">
        撤销
      </a-button>
    </a-space>
  </a-form>
</template>
