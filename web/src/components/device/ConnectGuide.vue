<script setup lang="ts">
import type { Device } from '@/api/types'
import type { ProxyEndpoint } from '@/utils/device'
import { EyeInvisibleOutlined, EyeOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, ref } from 'vue'
import CopyField from '@/components/common/CopyField.vue'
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

/** Step-by-step "how do I use this on my VM" guide, one tab per environment. */
const props = withDefaults(defineProps<{ device: Device, bordered?: boolean }>(), { bordered: false })

const { status } = storeToRefs(useStatusStore())
const showPassword = ref(false)
const tab = ref('linux')
const macService = ref('Wi-Fi')

const host = computed(() => proxyHost(status.value?.proxy.publicHost, status.value?.proxy.listen, window.location.hostname))
const port = computed(() => status.value?.proxy.port ?? 1080)
const noPublicHost = computed(() => !!status.value && !status.value.proxy.publicHost)
const MASK = '••••••••'

function endpoint(password: string): ProxyEndpoint {
  return { host: host.value, port: port.value, username: props.device.username, password }
}

/** Build a snippet with the real password (copied) and a masked version (shown). */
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

const items = [
  { key: 'linux', label: 'Linux 终端（临时）' },
  { key: 'linux-perm', label: 'Linux 永久' },
  { key: 'macos', label: 'macOS' },
  { key: 'windows', label: 'Windows' },
  { key: 'apps', label: '浏览器 / 其他软件' },
  { key: 'verify', label: '验证' },
]
</script>

<template>
  <a-card id="connect" title="接入教程：在 VM 上怎么用" :variant="bordered ? 'outlined' : 'borderless'">
    <template #extra>
      <a-button size="small" type="text" @click="showPassword = !showPassword">
        <template #icon>
          <EyeInvisibleOutlined v-if="showPassword" />
          <EyeOutlined v-else />
        </template>
        {{ showPassword ? '隐藏密码' : '显示密码' }}
      </a-button>
    </template>

    <a-alert v-if="noPublicHost" type="warning" show-icon class="mb-3">
      <template #title>
        还没设置服务器地址，下面的命令暂时用了 <code class="mono">{{ host }}</code>，VM 可能连不上。
        <RouterLink to="/system">
          去设置
        </RouterLink>
      </template>
    </a-alert>
    <p class="mt-0 mb-3 text-[13px] color-ant-text-secondary">
      选择 VM 的系统，点“复制”后粘贴到 VM 的终端里执行即可。复制的内容包含真实密码（页面上默认隐藏）。
    </p>

    <a-tabs v-model:active-key="tab" :items="items" size="small">
      <template #contentRender="{ item }">
        <div class="grid gap-4">
          <template v-if="item.key === 'linux'">
            <ConnectSnippet title="当前终端走代理" :code="s.exports.code" :display="s.exports.display">
              只对当前终端窗口生效，关掉就失效，适合先试一试。<code>curl</code>、<code>wget</code>、<code>git</code>、<code>pip</code>、<code>npm</code> 等大多数命令行工具都会自动使用。
              本机地址不走代理；较新的 curl / Python / Go 程序也会让内网地址（10.x / 172.16-31.x / 192.168.x）不走代理，旧版 curl、wget 仍会经过代理，但服务器端的“局域网直连”规则会让它们直连，一般不影响使用。
            </ConnectSnippet>
            <ConnectSnippet title="取消" :code="envUnsetBlock()" />
          </template>

          <template v-else-if="item.key === 'linux-perm'">
            <ConnectSnippet title="所有终端永久生效" :code="s.persistent.code" :display="s.persistent.display">
              写入 <code>{{ PROFILE_PATH }}</code>，以后每次登录都会自动设置；当前终端也立即生效。
              需要 sudo 权限（root 用户可直接执行）。取消：<code>sudo rm {{ PROFILE_PATH }}</code> 后重新登录。
            </ConnectSnippet>
            <ConnectSnippet title="apt（Debian / Ubuntu 装软件）" :code="s.apt.code" :display="s.apt.display">
              <code>sudo apt</code> 不会读取上面的环境变量，需要单独配置。写入 <code>{{ APT_PATH }}</code>，删除该文件即可取消。
            </ConnectSnippet>
            <ConnectSnippet title="Docker（拉取镜像）" :code="s.docker.code" :display="s.docker.display">
              让 <code>docker pull</code> 走代理：写入 <code>{{ DOCKER_DROPIN_PATH }}</code> 并重启 Docker（正在运行的容器会被重启）。
              这只影响 Docker 自己拉镜像，容器内的程序仍需要自己设置代理。
            </ConnectSnippet>
          </template>

          <template v-else-if="item.key === 'macos'">
            <div class="flex flex-wrap items-center gap-2 text-[13px]">
              <span>网络服务名称</span>
              <a-input v-model:value="macService" class="max-w-[200px]" size="small" />
              <span class="color-ant-text-tertiary">一般是 Wi-Fi；有线网可能叫 Ethernet / USB 10/100/1000 LAN。</span>
            </div>
            <ConnectSnippet title="设置系统 SOCKS 代理" :code="s.mac.code" :display="s.mac.display">
              Safari 等使用系统代理的程序会走代理。如提示权限不足，在命令前加 <code>sudo</code>。
              查看所有网络服务名称：<code>networksetup -listallnetworkservices</code>。
              注意：Chrome 不支持带密码的 SOCKS 代理，浏览器请看“浏览器 / 其他软件”。
            </ConnectSnippet>
            <ConnectSnippet title="关闭系统 SOCKS 代理" :code="macosSocksOffScript(macService.trim() || 'Wi-Fi')" />
            <ConnectSnippet title="终端走代理（zsh / bash）" :code="s.exports.code" :display="s.exports.display">
              系统代理对终端无效，终端需要单独设置。只对当前窗口生效；想永久生效可把这几行加到 <code>~/.zshrc</code> 末尾。
            </ConnectSnippet>
          </template>

          <template v-else-if="item.key === 'windows'">
            <ConnectSnippet title="PowerShell（当前窗口）" lang="powershell" :code="s.ps.code" :display="s.ps.display">
              在 PowerShell 中粘贴执行，只对当前窗口生效。curl.exe、git、pip、npm 等命令行工具会使用。
            </ConnectSnippet>
            <ConnectSnippet title="PowerShell（以后都生效）" lang="powershell" :code="s.psUser.code" :display="s.psUser.display">
              保存为当前用户的环境变量，之后新打开的窗口和程序都会使用。取消：系统设置里搜索“编辑账户的环境变量”，删除这几项。
            </ConnectSnippet>
            <div>
              <div class="text-[13px] font-500 mb-1.5">
                系统代理（浏览器等）
              </div>
              <ol class="m-0 pl-5 text-[13px] leading-7">
                <li>打开 设置 → 网络和 Internet → 代理。</li>
                <li>在“手动设置代理”中点“设置”，打开“使用代理服务器”。</li>
                <li>代理 IP 地址填 <code class="mono">{{ host }}</code>，端口填 <code class="mono">{{ port }}</code>，保存。</li>
                <li>浏览器访问网页时会弹出登录框，填入用户名和密码（见“浏览器 / 其他软件”）。</li>
              </ol>
              <a-alert type="info" show-icon class="mt-2">
                <template #title>
                  Windows 系统代理没有填写用户名密码的地方，部分程序会直接连接失败。推荐用上面的环境变量，或在软件自己的代理设置里填写用户名密码。
                </template>
              </a-alert>
            </div>
          </template>

          <template v-else-if="item.key === 'apps'">
            <p class="m-0 text-[13px] color-ant-text-secondary">
              在软件的“代理设置”里按下表填写。SOCKS5 和 HTTP 用同一个端口，选哪个都行；大多数浏览器不支持带密码的 SOCKS5，请选 HTTP。
            </p>
            <div class="grid gap-2 max-w-[560px]">
              <CopyField label="类型" :value="device.access === 'http' ? 'HTTP' : 'SOCKS5'" :display="device.access === 'http' ? 'HTTP（也可选 SOCKS5）' : 'SOCKS5（也可选 HTTP）'" />
              <CopyField label="服务器" :value="host" />
              <CopyField label="端口" :value="String(port)" />
              <CopyField label="用户名" :value="device.username" />
              <CopyField label="密码" :value="device.password" :display="showPassword ? device.password : MASK" />
              <CopyField label="地址:端口" :value="hostPort(host, port)" />
            </div>
            <div class="text-[12.5px] color-ant-text-tertiary">
              如果软件有“远程 DNS / 通过代理解析域名”的选项，请打开，这样按网站分流的规则才能准确生效。
            </div>
          </template>

          <template v-else-if="item.key === 'verify'">
            <ConnectSnippet title="Linux / macOS" :code="s.verifySocks.code" :display="s.verifySocks.display">
              正常会输出十几行文字，其中 <code>ip=</code> 是出口 IP（应该是节点的 IP，而不是 VM 自己的），<code>loc=</code> 是出口所在国家/地区代码（如 US、JP、HK）。
              如果卡住或报错 <code>407</code>，说明用户名密码不对；报 <code>Connection refused</code> 说明服务器地址或端口不通。
            </ConnectSnippet>
            <ConnectSnippet title="Windows（PowerShell）" lang="powershell" :code="s.verifyWin.code" :display="s.verifyWin.display">
              Windows 10 及以上自带 <code>curl.exe</code>（注意要带 .exe，否则会调用 PowerShell 自己的命令）。
            </ConnectSnippet>
            <ConnectSnippet title="用 HTTP 代理测试" :code="s.verifyHttp.code" :display="s.verifyHttp.display" />
            <div class="text-[12.5px] color-ant-text-tertiary">
              检测地址：<code>{{ TRACE_URL }}</code>。也可以直接点本页的“检测连接”，由服务器用这台设备的账号测一次。
            </div>
          </template>
        </div>
      </template>
    </a-tabs>
  </a-card>
</template>
