<script setup lang="ts">
import type { ThemeMode } from '@/stores/theme'
import { DesktopOutlined, MoonOutlined, SunOutlined } from '@antdv-next/icons'
import { computed, h } from 'vue'
import { useThemeStore } from '@/stores/theme'

/** 跟随系统 / 浅色 / 深色 segmented control; `compact` = icons only. */
const props = withDefaults(defineProps<{ compact?: boolean, block?: boolean }>(), { compact: false, block: false })
const themeStore = useThemeStore()

const LABELS: Record<ThemeMode, string> = { system: '跟随系统', light: '浅色', dark: '深色' }
const ICONS = { system: DesktopOutlined, light: SunOutlined, dark: MoonOutlined }

const options = computed(() => (['system', 'light', 'dark'] as const).map(v => props.compact
  ? { value: v, icon: h(ICONS[v]), title: LABELS[v] }
  : { value: v, label: LABELS[v], icon: h(ICONS[v]) }))

const mode = computed({
  get: () => themeStore.mode,
  set: (v: ThemeMode) => themeStore.setMode(v),
})
</script>

<template>
  <a-segmented
    v-model:value="mode"
    :options="options"
    size="small"
    :block="block"
    :aria-label="`外观：${LABELS[themeStore.mode]}`"
  />
</template>
