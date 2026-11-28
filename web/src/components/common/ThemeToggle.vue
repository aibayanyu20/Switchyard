<script setup lang="ts">
import { BulbOutlined, MoonOutlined, SunOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useThemeStore } from '@/stores/theme'

const themeStore = useThemeStore()
const tip = computed(() => ({ system: '主题：跟随系统', light: '主题：浅色', dark: '主题：深色' })[themeStore.mode])
const icon = computed(() => ({ system: BulbOutlined, light: SunOutlined, dark: MoonOutlined })[themeStore.mode])
</script>

<template>
  <a-tooltip :title="`${tip}（点击切换）`">
    <a-button type="text" :aria-label="tip" @click="themeStore.cycle()">
      <template #icon>
        <component :is="icon" />
      </template>
    </a-button>
  </a-tooltip>
</template>
