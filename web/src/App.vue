<script setup lang="ts">
import type { ConfigProviderProps } from 'antdv-next'
import { theme as antTheme } from 'antdv-next'
import zhCN from 'antdv-next/locale/zh_CN'
import { computed } from 'vue'
import FeedbackBridge from '@/components/common/FeedbackBridge.vue'
import { useThemeStore } from '@/stores/theme'
import { fontBody, fontMono, palette, radius } from '@/theme/palette'

const themeStore = useThemeStore()

const themeConfig = computed<ConfigProviderProps['theme']>(() => {
  const dark = themeStore.isDark
  const p = dark ? palette.dark : palette.light
  return {
    algorithm: dark ? antTheme.darkAlgorithm : antTheme.defaultAlgorithm,
    token: {
      colorPrimary: p.accent,
      colorInfo: p.accent,
      colorLink: p.accent,
      colorLinkHover: p['accent-hover'],
      colorSuccess: p.ok,
      colorWarning: p.warn,
      colorError: p.bad,
      colorBgLayout: p.bg,
      colorBgContainer: p.surface,
      colorBgElevated: p.raised,
      colorFillTertiary: p.sunken,
      colorBorder: p['line-strong'],
      colorBorderSecondary: p.line,
      colorText: p.fg,
      colorTextSecondary: p.muted,
      colorTextTertiary: p.faint,
      colorTextLightSolid: p['on-accent'],
      fontFamily: fontBody,
      fontFamilyCode: fontMono,
      fontSize: 14,
      borderRadius: radius.md,
      borderRadiusLG: radius.lg,
      borderRadiusSM: radius.sm,
      controlHeight: 36,
      controlHeightLG: 44,
      motionDurationMid: '0.18s',
    },
    components: {
      Menu: {
        itemHeight: 40,
        itemBorderRadius: radius.md,
        itemSelectedBg: p['accent-soft'],
        itemSelectedColor: p.accent,
      },
      Card: { bodyPadding: 20 },
      // size="small" tables (data-dense lists) get 8px rows; default tables keep 12px
      Table: { headerBg: p.sunken, cellPaddingBlock: 12, cellPaddingBlockSM: 8 },
      Modal: { borderRadiusLG: radius.xl },
      Drawer: { borderRadiusLG: radius.xl },
      Segmented: { trackBg: p.sunken },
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
