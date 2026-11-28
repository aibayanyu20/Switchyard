<script setup lang="ts">
import type { ConfigProviderProps } from 'antdv-next'
import { theme as antTheme } from 'antdv-next'
import zhCN from 'antdv-next/locale/zh_CN'
import { computed } from 'vue'
import FeedbackBridge from '@/components/common/FeedbackBridge.vue'
import { useThemeStore } from '@/stores/theme'

const themeStore = useThemeStore()

const FONT = '"IBM Plex Sans", "PingFang SC", "Hiragino Sans GB", "Microsoft YaHei", system-ui, sans-serif'
const MONO = '"JetBrains Mono", "SF Mono", Menlo, Consolas, monospace'

const themeConfig = computed<ConfigProviderProps['theme']>(() => {
  const dark = themeStore.isDark
  return {
    algorithm: dark ? antTheme.darkAlgorithm : antTheme.defaultAlgorithm,
    token: {
      colorPrimary: dark ? '#7a9cf5' : '#2f5bd3',
      colorInfo: dark ? '#7a9cf5' : '#2f5bd3',
      colorSuccess: dark ? '#4cc38a' : '#1f8a5b',
      colorWarning: dark ? '#e0ad50' : '#b7791f',
      colorError: dark ? '#f07a73' : '#c2413b',
      colorBgLayout: dark ? '#0f141b' : '#f5f7fa',
      colorBgContainer: dark ? '#161d27' : '#ffffff',
      colorBorder: dark ? '#34405a' : '#c6cfdc',
      colorBorderSecondary: dark ? '#263040' : '#dde3ec',
      fontFamily: FONT,
      fontFamilyCode: MONO,
      borderRadius: 8,
    },
  }
})
</script>

<template>
  <a-config-provider :theme="themeConfig" :locale="zhCN">
    <a-app>
      <FeedbackBridge />
      <router-view />
    </a-app>
  </a-config-provider>
</template>
