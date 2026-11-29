<script setup lang="ts">
import { CloudServerOutlined, RightOutlined } from '@antdv-next/icons'
import { computed, onMounted } from 'vue'
import { RouterLink } from 'vue-router'
import { useRelaysStore } from '@/stores/relays'
import { isExitServer } from '@/utils/servers'

/** 首页: 「有一台自己的 VPS？一键搭成翻墙出口」 until a server with exit protocols exists. */
const relays = useRelaysStore()
onMounted(() => { void relays.ensure() })
const show = computed(() => relays.loaded && !relays.relays.some(isExitServer))
</script>

<template>
  <RouterLink v-if="show" :to="{ name: 'servers', query: { add: '1' } }" class="sy-promo">
    <span class="sy-promo-icon" aria-hidden="true"><CloudServerOutlined /></span>
    <span class="min-w-0 flex-1">
      <span class="block text-body font-600">有一台自己的 VPS？一键搭成翻墙出口</span>
      <span class="block text-body-sm text-sy-muted">填上 SSH 信息，自动安装 VLESS Reality / Hysteria2 等协议并生成节点</span>
    </span>
    <RightOutlined class="text-sy-faint" />
  </RouterLink>
</template>

<style scoped>
.sy-promo {
  display: flex;
  align-items: center;
  gap: 14px;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  color: var(--sy-fg);
  text-decoration: none;
  transition: border-color .15s ease-out, box-shadow .15s ease-out;
}
.sy-promo:hover {
  border-color: var(--sy-accent);
  box-shadow: var(--sy-e1);
}
.sy-promo-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 40px;
  height: 40px;
  border-radius: var(--sy-radius-lg);
  background: var(--sy-signal-soft);
  color: var(--sy-signal);
  font-size: 20px;
}
</style>
