<script setup lang="ts">
import type { ServerInfo } from '@/api/types'
import { computed } from 'vue'
import { daysLeft } from '@/utils/serverInfo'

/** 我的服务器 bookkeeping fields (v0.11): purchase, expiry, renewal, free note. */
const info = defineModel<ServerInfo>('info', { required: true })
defineProps<{ compact?: boolean }>()

function set<K extends keyof ServerInfo>(k: K, v: ServerInfo[K]) {
  info.value = { ...info.value, [k]: v }
}
const left = computed(() => daysLeft(info.value.expiresAt))
const expiryHint = computed(() => {
  const l = left.value
  if (l === null)
    return '到期前 7 天会在用量页提醒你（设置了自动续费则只在过期后提醒）'
  if (l < 0)
    return `已经过期 ${-l} 天`
  return l === 0 ? '今天到期' : `还有 ${l} 天到期`
})
const urlBad = computed(() => !!info.value.renewUrl && !/^https?:\/\/[^\s/]+/i.test(info.value.renewUrl.trim()))
</script>

<template>
  <div class="grid gap-x-4 gap-y-3" :class="compact ? '' : 'sm:grid-cols-2'">
    <label class="grid content-start gap-1">
      <span class="text-body-sm">服务商</span>
      <a-input :value="info.provider" :maxlength="64" placeholder="例如 搬瓦工、Vultr、阿里云" @update:value="(v: string) => set('provider', v)" />
    </label>
    <label class="grid content-start gap-1">
      <span class="text-body-sm">费用</span>
      <a-input :value="info.price" :maxlength="64" placeholder="例如 $49.99/年、¥30/月" @update:value="(v: string) => set('price', v)" />
    </label>
    <div class="grid content-start gap-1">
      <span class="text-body-sm">购买日期</span>
      <a-date-picker :value-format="'YYYY-MM-DD'" :value="info.purchasedAt || undefined" placeholder="选择日期" class="w-full" @change="(v: any) => set('purchasedAt', typeof v === 'string' ? v : '')" />
    </div>
    <div class="grid content-start gap-1">
      <span class="text-body-sm">到期日期</span>
      <a-date-picker :value-format="'YYYY-MM-DD'" :value="info.expiresAt || undefined" placeholder="选择日期" class="w-full" @change="(v: any) => set('expiresAt', typeof v === 'string' ? v : '')" />
      <span class="text-caption" :class="left !== null && left <= 7 ? 'text-sy-warn' : 'text-sy-faint'">{{ expiryHint }}</span>
    </div>
    <label class="grid content-start gap-1" :class="compact ? '' : 'sm:col-span-2'">
      <span class="text-body-sm">续费网址</span>
      <a-input :value="info.renewUrl" :maxlength="2048" :status="urlBad ? 'error' : undefined" placeholder="https://… 服务商的续费 / 账单页面" class="mono" @update:value="(v: string) => set('renewUrl', v)" />
      <span v-if="urlBad" class="text-caption text-sy-bad">请填 http:// 或 https:// 开头的网址</span>
    </label>
    <div class="sy-row justify-between gap-3" :class="compact ? '' : 'sm:col-span-2'">
      <div class="min-w-0">
        <div class="text-body-sm">
          自动续费
        </div>
        <div class="text-caption text-sy-faint">
          服务商那边开了自动扣费就打开，到期前就不再提醒
        </div>
      </div>
      <a-switch :checked="info.autoRenew" aria-label="自动续费" @change="(v: any) => set('autoRenew', !!v)" />
    </div>
    <label class="grid content-start gap-1" :class="compact ? '' : 'sm:col-span-2'">
      <span class="text-body-sm">备注</span>
      <a-textarea
        :value="info.note"
        :maxlength="2000"
        show-count
        :auto-size="{ minRows: 3, maxRows: 10 }"
        placeholder="购买时的套餐、线路、订单号、优惠码……想记的都可以写在这里（明文保存，不要写密码）"
        @update:value="(v?: string | number) => set('note', String(v ?? ''))"
      />
    </label>
  </div>
</template>
