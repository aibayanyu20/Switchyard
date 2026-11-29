<script setup lang="ts">
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
</script>

<template>
  <AdvancedSection storage-key="rules-why-no" title="为什么没有进程名、WiFi 等条件？">
    <p class="text-body-sm color-ant-text-secondary m-0">
      进程名/路径、安卓应用、系统用户、Wi-Fi 名称、网络类型、Clash 模式等条件，只有当 sing-box 运行在发出流量的那台设备上时才知道。Switchyard 在路由器/服务器上统一转发，看不到你手机里是哪个 App 发出的请求，所以不提供。想让不同设备走不同线路，请直接给设备单独设置规则。
    </p>
  </AdvancedSection>
</template>
