<script setup lang="ts">
import type { Relay } from '@/api/types'
import { relayStatusMeta } from '@/utils/relay'
import { hasRelayRole } from '@/utils/servers'

/**
 * 直接当出口 with a server in 「连接方式」: home cannot dial the new machine, so its nodes should go
 * through that server as well (needs its relay role).
 */
defineProps<{
  /** the server chosen in 连接方式 */
  jump: Relay
  /** 同时开启中转功能 is on */
  alsoRelay?: boolean
}>()
const on = defineModel<boolean>({ required: true })
</script>

<template>
  <div class="grid gap-1 text-caption">
    <template v-if="hasRelayRole(jump)">
      <a-checkbox v-model:checked="on">
        上网流量也经由它中转（推荐）
      </a-checkbox>
      <div v-if="!on" class="text-sy-warn">
        生成的节点会从家里直接连这台服务器，家里连不上它就用不了。
      </div>
      <div v-else-if="jump.status !== 'ready'" class="text-sy-warn">
        「{{ jump.name }}」的中转现在是「{{ relayStatusMeta(jump.status).label }}」，等它正常运行后，这里的节点才能用。
      </div>
      <div v-else class="text-sy-faint">
        生成的节点先连「{{ jump.name }}」，再由它连到这台服务器。订阅也一样：Clash 和 sing-box 会自动经由中转，为此「{{ jump.name }}」会自动重新部署一次，多用一个端口。Shadowrocket、Quantumult X 和分享链接带不了中转，它们连「{{ jump.name }}」的「转发端口」，由它转到这台服务器：每个协议再多用一个端口。这些端口有安全组的要放行（TCP 和 UDP），NAT 机器要多留几个映射；放行或加好映射后一分钟内会自动确认，不用再重新部署。订阅里还会保留一个直接连这台服务器、名字后面带「直连」的节点，在不需要中转的地方可以手动选它（可以在服务器页面关掉）。以后还可以在服务器详情里再加几台中转：每台多一组「· 经 它的名字」的节点，手动选择；自动选择仍然只用这一台。
      </div>
    </template>
    <div v-else class="text-sy-warn">
      「{{ jump.name }}」没有开启中转功能，生成的节点会从家里直接连这台服务器，可能用不了。请先到「{{ jump.name }}」的页面打开「中转功能」并重新部署，再回来添加。
    </div>
    <div v-if="alsoRelay" class="text-sy-warn">
      你还选了「同时开启中转功能」：别的节点经由这台服务器时，仍然从家里直接连它，家里连不上就用不了。
    </div>
  </div>
</template>
