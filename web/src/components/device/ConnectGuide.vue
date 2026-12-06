<script setup lang="ts">
import type { Device } from '@/api/types'
import type { ConnectOs } from '@/components/onboarding/onboarding'
import type { ProxyEndpoint } from '@/utils/device'
import { EyeInvisibleOutlined, EyeOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
import { guessOs } from '@/components/onboarding/onboarding'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useStatusStore } from '@/stores/status'
import {
  APT_PATH,
  aptProxyScript,
  DOCKER_DROPIN_PATH,
  dockerProxyScript,
  envExportBlock,
  envUnsetBlock,
  linuxPersistentScript,
  macosSocksOffScript,
  macosSocksScript,
  maskSnippet,
  PASSWORD_PLACEHOLDER,
  powershellEnv,
  powershellPersistent,
  PROFILE_PATH,
  proxyHost,
  TRACE_URL,
  verifyCmd,
} from '@/utils/device'
import { hostPort } from '@/utils/format'
import ConnectSnippet from './ConnectSnippet.vue'

/**
 * 「在设备上设置代理」: one tab per kind of device, the one the user is browsing from first.
 * Copied commands contain the real password; the page shows it masked unless 显示密码.
 */
const props = withDefaults(defineProps<{
  device: Device
  bordered?: boolean
  /** inside the add-device wizard: no card chrome */
  compact?: boolean
}>(), { bordered: false, compact: false })

const { status } = storeToRefs(useStatusStore())
const showPassword = ref(false)
const tab = ref<ConnectOs>(typeof navigator !== 'undefined' ? guessOs(navigator.userAgent) : 'browser')
const macService = ref('Wi-Fi')

const host = computed(() => proxyHost(status.value?.proxy.publicHost, status.value?.proxy.listen, window.location.hostname))
const port = computed(() => status.value?.proxy.port ?? 1080)
const noPublicHost = computed(() => !!status.value && !status.value.proxy.publicHost)
const MASK = '••••••••'

function endpoint(password: string): ProxyEndpoint {
  return { host: host.value, port: port.value, username: props.device.username, password }
}

/** the real snippet (copied) and a masked one (shown) */
function snip(build: (e: ProxyEndpoint) => string) {
  const code = build(endpoint(props.device.password))
  return { code, display: showPassword.value ? code : maskSnippet(build(endpoint(PASSWORD_PLACEHOLDER)), MASK) }
}

const s = computed(() => ({
  exports: snip(e => envExportBlock(e)),
  persistent: snip(e => linuxPersistentScript(e)),
  apt: snip(e => aptProxyScript(e)),
  docker: snip(e => dockerProxyScript(e)),
  mac: snip(e => macosSocksScript(e, macService.value.trim() || 'Wi-Fi')),
  ps: snip(e => powershellEnv(e)),
  psUser: snip(e => powershellPersistent(e)),
  verifySocks: snip(e => verifyCmd(e, 'socks')),
  verifyHttp: snip(e => verifyCmd(e, 'http')),
  verifyWin: snip(e => verifyCmd(e, 'http').replace(/^curl /, 'curl.exe ')),
}))

const TABS: { label: string, value: ConnectOs }[] = [
  { label: 'Windows', value: 'windows' },
  { label: 'macOS', value: 'macos' },
  { label: 'Linux', value: 'linux' },
  { label: '手机', value: 'mobile' },
  { label: '浏览器', value: 'browser' },
]
const password = computed(() => showPassword.value ? props.device.password : MASK)
</script>

<template>
  <SectionCard id="connect" title="在设备上设置代理" :variant="compact ? 'plain' : 'default'">
    <template #extra>
      <a-button size="small" type="text" @click="showPassword = !showPassword">
        <template #icon>
          <EyeInvisibleOutlined v-if="showPassword" />
          <EyeOutlined v-else />
        </template>
        {{ showPassword ? '隐藏密码' : '显示密码' }}
      </a-button>
    </template>

    <div class="sy-stack">
      <a-alert v-if="noPublicHost" type="warning" show-icon>
        <template #title>
          还没确认服务器地址，下面暂时用了 <code class="mono">{{ host }}</code>，设备可能连不上。
          <RouterLink :to="{ path: '/system', query: { tab: 'general', focus: 'publicHost' } }">
            去确认
          </RouterLink>
        </template>
      </a-alert>

      <a-segmented v-model:value="tab" :options="TABS" block class="sy-cg-tabs" />

      <!-- Windows -->
      <template v-if="tab === 'windows'">
        <ConnectSnippet title="在 PowerShell 里粘贴执行" lang="powershell" :code="s.ps.code" :display="s.ps.display">
          只对这个窗口生效。curl.exe、git、pip、npm 等命令行工具会自动走代理。
        </ConnectSnippet>
        <div>
          <div class="text-body font-500 mb-1">
            想让浏览器也走代理
          </div>
          <ol class="text-body-sm sy-cg-steps">
            <li>打开 设置 → 网络和 Internet → 代理，在「手动设置代理」里点「设置」。</li>
            <li>代理 IP 填 <code class="mono">{{ host }}</code>，端口填 <code class="mono">{{ port }}</code>，保存。</li>
            <li>浏览器弹出登录框时，填用户名 <code class="mono">{{ device.username }}</code> 和密码。</li>
          </ol>
        </div>
      </template>

      <!-- macOS -->
      <template v-else-if="tab === 'macos'">
        <div class="sy-row flex-wrap text-body-sm">
          <a-space-compact size="small">
            <a-space-addon>网络名称</a-space-addon>
            <a-input v-model:value="macService" class="sy-cg-svc" aria-label="网络服务名称" />
          </a-space-compact>
          <span class="sy-cg-faint">一般是 Wi-Fi；有线网可能叫 Ethernet</span>
        </div>
        <ConnectSnippet title="在「终端」里粘贴执行（设置系统代理）" :code="s.mac.code" :display="s.mac.display">
          Safari 等用系统代理的程序会走代理。Chrome 不支持带密码的 SOCKS，请看「浏览器」。
        </ConnectSnippet>
        <ConnectSnippet title="终端里的命令也走代理" :code="s.exports.code" :display="s.exports.display">
          只对当前窗口生效；想一直生效，把这几行加到 <code>~/.zshrc</code> 末尾。
        </ConnectSnippet>
      </template>

      <!-- Linux -->
      <template v-else-if="tab === 'linux'">
        <ConnectSnippet title="在终端里粘贴执行" :code="s.exports.code" :display="s.exports.display">
          只对当前终端生效，关掉就失效，适合先试一试。想一直生效，看下面「高级」。
        </ConnectSnippet>
      </template>

      <!-- 手机 -->
      <template v-else-if="tab === 'mobile'">
        <a-alert type="info" show-icon>
          <template #title>
            手机、平板更推荐用「改网关（旁路由）」方式，不用每次填代理。
          </template>
        </a-alert>
        <ol class="text-body-sm sy-cg-steps">
          <li>打开 设置 → 无线局域网（Wi-Fi），点当前 Wi-Fi 右边的 ⓘ / 详情。</li>
          <li>找到「配置代理」/「代理」，选「手动」。</li>
          <li>按下面填写，打开「鉴定 / 认证」并填用户名和密码，保存。</li>
        </ol>
        <div class="sy-cg-fields">
          <CopyField label="服务器" :value="host" />
          <CopyField label="端口" :value="String(port)" />
          <CopyField label="用户名" :value="device.username" />
          <CopyField label="密码" :value="device.password" :display="password" />
        </div>
      </template>

      <!-- 浏览器 / 其他软件 -->
      <template v-else>
        <p class="text-body-sm sy-cg-muted m-0">
          在浏览器或软件的「代理设置」里按下面填写。大多数浏览器不支持带密码的 SOCKS5，请选 HTTP。
        </p>
        <div class="sy-cg-fields">
          <CopyField label="类型" value="HTTP" display="HTTP（也可选 SOCKS5，同一个端口）" />
          <CopyField label="服务器" :value="host" />
          <CopyField label="端口" :value="String(port)" />
          <CopyField label="用户名" :value="device.username" />
          <CopyField label="密码" :value="device.password" :display="password" />
          <CopyField label="地址:端口" :value="hostPort(host, port)" />
        </div>
        <div class="text-caption sy-cg-faint">
          如果软件有「通过代理解析域名 / 远程 DNS」的选项，请打开，按网站分流才准确。
        </div>
      </template>

      <AdvancedSection storage-key="connect-cli" title="高级：更多命令行">
        <div class="sy-stack">
          <template v-if="tab === 'windows'">
            <ConnectSnippet title="PowerShell（以后都生效）" lang="powershell" :code="s.psUser.code" :display="s.psUser.display">
              保存为当前用户的环境变量，之后新打开的程序都会用。取消：系统设置里搜索「编辑账户的环境变量」删掉这几项。
            </ConnectSnippet>
            <ConnectSnippet title="验证" lang="powershell" :code="s.verifyWin.code" :display="s.verifyWin.display">
              输出里的 <code>ip=</code> 应该是节点的 IP。
            </ConnectSnippet>
          </template>
          <template v-else-if="tab === 'macos'">
            <ConnectSnippet title="关闭系统 SOCKS 代理" :code="macosSocksOffScript(macService.trim() || 'Wi-Fi')" />
            <ConnectSnippet title="验证" :code="s.verifySocks.code" :display="s.verifySocks.display" />
          </template>
          <template v-else>
            <ConnectSnippet title="所有终端永久生效" :code="s.persistent.code" :display="s.persistent.display">
              写入 <code>{{ PROFILE_PATH }}</code>，需要 sudo。取消：<code>sudo rm {{ PROFILE_PATH }}</code> 后重新登录。
            </ConnectSnippet>
            <ConnectSnippet title="apt（Debian / Ubuntu 装软件）" :code="s.apt.code" :display="s.apt.display">
              写入 <code>{{ APT_PATH }}</code>，删除该文件即可取消。
            </ConnectSnippet>
            <ConnectSnippet title="Docker 拉镜像" :code="s.docker.code" :display="s.docker.display">
              写入 <code>{{ DOCKER_DROPIN_PATH }}</code> 并重启 Docker（运行中的容器会被重启）。
            </ConnectSnippet>
            <ConnectSnippet title="取消终端代理" :code="envUnsetBlock()" />
            <ConnectSnippet title="验证（SOCKS5）" :code="s.verifySocks.code" :display="s.verifySocks.display">
              输出里的 <code>ip=</code> 是出口 IP，<code>loc=</code> 是国家/地区。报 <code>407</code> 是用户名密码不对。
            </ConnectSnippet>
            <ConnectSnippet title="验证（HTTP）" :code="s.verifyHttp.code" :display="s.verifyHttp.display" />
          </template>
          <div class="text-caption sy-cg-faint">
            检测地址：<code>{{ TRACE_URL }}</code>
          </div>
        </div>
      </AdvancedSection>
    </div>
  </SectionCard>
</template>

<style scoped>
.sy-cg-tabs {
  max-width: 560px;
}
.sy-cg-steps {
  margin: 0;
  padding-inline-start: 20px;
  line-height: 26px;
}
.sy-cg-fields {
  display: grid;
  gap: 8px;
  max-width: 560px;
}
.sy-cg-svc {
  width: 160px;
}
.sy-cg-muted {
  color: var(--sy-muted);
}
.sy-cg-faint {
  color: var(--sy-faint);
}
@media (max-width: 479px) {
  .sy-cg-tabs :deep(.ant-segmented-item-label) {
    padding-inline: 4px;
    font-size: 12px;
  }
}
</style>
