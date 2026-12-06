<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import { computed, nextTick, onMounted, shallowRef, useTemplateRef, watch } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useApplyStore } from '@/stores/apply'
import { feedback } from '@/utils/feedback'
import { isIPOrCIDR } from '@/utils/smartInput'
import { flashField, useSettingsDraft } from './settingsModel'

/** 系统设置 · 高级: 下载与更新, 检测, 订阅, DNS, 日志. */
const props = defineProps<{ focus?: string }>()
const emit = defineEmits<{ dirtyChange: [dirty: boolean] }>()

const applyStore = useApplyStore()
const { draft, dirty, count, saving, reset, commit, loaded, failed, load } = useSettingsDraft()
watch(dirty, v => emit('dirtyChange', v), { immediate: true })

const formRef = shallowRef<FormInstance>()
const rootRef = useTemplateRef<HTMLElement>('root')

onMounted(async () => {
  await load()
  await nextTick()
  if (props.focus)
    flashField(rootRef.value, props.focus)
})

const LOOPBACK = ['127.0.0.1', '::1']
const trustedProxies = computed<string[]>({
  get: () => draft.value.trustedProxies ?? [],
  set: v => (draft.value.trustedProxies = v.map(x => x.trim()).filter(Boolean)),
})
const hasLoopback = computed(() => LOOPBACK.every(x => trustedProxies.value.includes(x)))
function addLoopback() {
  trustedProxies.value = [...new Set([...trustedProxies.value, ...LOOPBACK])]
}

const logLevels = ['trace', 'debug', 'info', 'warn', 'error', 'fatal', 'panic'].map(v => ({ label: v, value: v }))

const rules = {
  dnsDirect: [{ required: true, message: '请输入 DNS' }],
  geositeUrl: [{ required: true, message: '必填' }, { pattern: /\{name\}/, message: '需包含 {name} 占位符' }],
  geoipUrl: [{ required: true, message: '必填' }, { pattern: /\{name\}/, message: '需包含 {name} 占位符' }],
  latencyTestUrl: [{ required: true, message: '必填' }, { type: 'url' as const, message: '请输入完整网址' }, { pattern: /^https:\/\//i, message: '必须以 https:// 开头' }],
  exitCheckUrl: [{ type: 'url' as const, message: '请输入完整网址，例如 https://www.cloudflare.com/cdn-cgi/trace' }],
  trustedProxies: [{ validator: (_: unknown, v: string[] | undefined) => {
    const bad = (v ?? []).filter(x => !isIPOrCIDR(x))
    return bad.length ? Promise.reject(new Error(`不是有效的 IP 或网段：${bad.join('、')}`)) : Promise.resolve()
  } }],
  subscriptionBaseUrl: [{ pattern: /^$|^https?:\/\/[^\s/?#@]+(?:\/[^\s?#]*)?$/i, message: '请填 http:// 或 https:// 开头的地址，例如 https://sub.example.com' }],
}

async function save() {
  try {
    await formRef.value?.validate()
  }
  catch {
    feedback.message.error('有填写不对的地方，改好后再保存')
    return
  }
  try {
    await commit()
    feedback.message.success(applyStore.savedText('设置'))
  }
  catch {}
}

defineExpose({ dirty, reset })
</script>

<template>
  <div ref="root" class="sy-stack">
    <a-alert type="info" show-icon title="这些设置一般不用改。改错了可能导致规则集下载失败或设备上不了网。" />
    <SectionCard v-if="failed" title="读取设置失败">
      <a-button @click="load">
        重试
      </a-button>
    </SectionCard>
    <SectionCard v-else-if="!loaded" :loading="true">
      <a-skeleton active />
    </SectionCard>
    <a-form v-else ref="formRef" layout="vertical" :model="draft" :rules="rules" class="sy-stack" @submit.prevent>
      <SectionCard title="下载与更新" description="分流规则用到的 geosite / geoip 规则集从哪里下载">
        <div data-focus="geositeUrl">
          <a-form-item name="geositeUrl" label="geosite 规则集地址" extra="{name} 会替换为规则集名称，例如 netflix、cn">
            <a-input v-model:value="draft.geositeUrl" class="mono" />
          </a-form-item>
        </div>
        <div data-focus="geoipUrl">
          <a-form-item name="geoipUrl" label="geoip 规则集地址" extra="{name} 会替换为规则集名称，例如 cn、private">
            <a-input v-model:value="draft.geoipUrl" class="mono" />
          </a-form-item>
        </div>
        <div data-focus="ruleSetDetour">
          <a-form-item name="ruleSetDetour" class="mb-0">
            <template #label>
              <span class="sy-row">规则集下载出口 <InfoTip text="下载 .srs 规则集文件时经过的出口。国内服务器访问 GitHub 困难时可以选一个节点。" /></span>
            </template>
            <OutboundSelect v-model:value="draft.ruleSetDetour" :warn-dead="false" no-block class="max-w-[360px]" />
          </a-form-item>
        </div>
      </SectionCard>

      <SectionCard title="检测" description="节点测速和设备「检测连接」用到的网址">
        <div data-focus="latencyTestUrl">
          <a-form-item name="latencyTestUrl" label="测速地址" extra="必须以 https:// 开头，返回 204 或很小的内容">
            <a-input v-model:value="draft.latencyTestUrl" class="mono" />
          </a-form-item>
        </div>
        <div data-focus="exitCheckUrl">
          <a-form-item name="exitCheckUrl" class="mb-0">
            <template #label>
              <span class="sy-row">出口检测地址 <InfoTip text="用来查看出口 IP 和地区。应返回 ip=… / loc=… 这样的文字（如 Cloudflare 的 /cdn-cgi/trace），或只返回一个 IP。" /></span>
            </template>
            <a-input v-model:value="draft.exitCheckUrl" class="mono" />
          </a-form-item>
        </div>
      </SectionCard>

      <SectionCard title="订阅">
        <div data-focus="subscriptionBaseUrl">
          <a-form-item name="subscriptionBaseUrl" extra="写进订阅链接和规则集地址里的地址。留空 = 用手机访问时的地址（只在家里的网络里能更新）。在外面也要更新，需要公网 IP 加端口映射、DDNS、反向代理或内网穿透。">
            <template #label>
              <span class="sy-row">订阅地址 <InfoTip text="订阅端口单独监听（默认 8881），只提供订阅，碰不到管理页面。例如 https://sub.example.com 或 http://192.168.1.10:8881。" /></span>
            </template>
            <a-input v-model:value="draft.subscriptionBaseUrl" class="mono max-w-[420px]" placeholder="例如 https://sub.example.com" allow-clear />
          </a-form-item>
        </div>
        <div data-focus="subscriptionUa">
          <a-form-item name="subscriptionUa" class="mb-0">
            <template #label>
              <span class="sy-row">下载外部订阅用的 UA <InfoTip text="下载订阅时服务器用的身份。有些机场按它返回不同格式，导入失败或节点为空时可以改成 clash-verge、clash.meta 或 sing-box 再试。" /></span>
            </template>
            <a-input v-model:value="draft.subscriptionUa" class="mono max-w-[360px]" placeholder="例如 clash.meta" />
          </a-form-item>
        </div>
      </SectionCard>

      <SectionCard title="订阅反向代理" description="订阅端口前面挂了 nginx、Caddy 之类的反向代理时才需要填">
        <div data-focus="trustedProxies">
          <a-form-item name="trustedProxies" class="mb-0" extra="填反向代理连过来时用的 IP（nginx 和 Switchyard 在同一台机器就填 127.0.0.1 和 ::1）。只有这些地址发来的 X-Forwarded-For 会被相信，代理要用 $proxy_add_x_forwarded_for 追加；不填 = 谁的都不信。">
            <template #label>
              <span class="sy-row">可信反向代理 <InfoTip text="经过反向代理后，所有拉订阅的请求看起来都来自代理本身，限速会被所有人共用。填上代理的地址，就能按真实来源 IP 限速、记录拉取 IP。只影响订阅端口，管理面板不受影响。注意：frp tcp、ssh 端口转发这类不加请求头的转发也是从 127.0.0.1 连过来的，用这类转发时不要填 127.0.0.1。" /></span>
            </template>
            <a-space-compact block class="max-w-[540px]">
              <a-select
                v-model:value="trustedProxies"
                mode="tags"
                :open="false"
                :token-separators="[',', ' ', '，']"
                class="mono flex-1 min-w-0"
                placeholder="例如 127.0.0.1、192.168.1.5，回车添加"
                aria-label="可信反向代理"
              />
              <a-button v-if="!hasLoopback" @click="addLoopback">
                nginx 在本机
              </a-button>
            </a-space-compact>
          </a-form-item>
        </div>
      </SectionCard>

      <SectionCard title="DNS">
        <div data-focus="dnsDirect">
          <a-form-item name="dnsDirect" class="mb-0" extra="例如 223.5.5.5、tls://1.1.1.1、https://1.1.1.1/dns-query">
            <template #label>
              <span class="sy-row">直连 DNS <InfoTip text="sing-box 解析节点域名和直连网站时使用。" /></span>
            </template>
            <a-input v-model:value="draft.dnsDirect" class="mono max-w-[360px]" />
          </a-form-item>
        </div>
      </SectionCard>

      <SectionCard title="日志">
        <div data-focus="logLevel">
          <a-form-item name="logLevel" label="日志级别" extra="排查问题时可以改成 info 或 debug" class="mb-0">
            <a-select v-model:value="draft.logLevel" :options="logLevels" class="max-w-[200px]" />
          </a-form-item>
        </div>
      </SectionCard>
    </a-form>

    <UnsavedBar :count="count" :saving="saving" @undo="reset" @save="save" />
  </div>
</template>
