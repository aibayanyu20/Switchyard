<script setup lang="ts">
import type { RuleContext } from '@/utils/layers'

/** The layers in evaluation order (v0.10: + 外部订阅); `current` is emphasised. */
defineProps<{ current?: RuleContext }>()

const steps: Array<{ key: RuleContext | 'external' | 'default', title: string, desc: string, tone: string }> = [
  { key: 'device', title: '设备规则', desc: '每台设备自己的规则', tone: 'accent' },
  { key: 'node', title: '节点规则', desc: '设备默认出口那个节点的规则', tone: 'signal' },
  { key: 'global', title: '全局规则', desc: '所有设备共用', tone: 'ok' },
  { key: 'external', title: '外部订阅规则', desc: '默认出口来自外部订阅时，用它自带的规则', tone: 'plain' },
  { key: 'default', title: '默认出口', desc: '都没命中时走', tone: 'plain' },
]
</script>

<template>
  <div>
    <div class="sy-mo">
      <template v-for="(s, i) in steps" :key="s.key">
        <span v-if="i" class="sy-mo-arrow" aria-hidden="true">→</span>
        <div class="sy-mo-step" :class="{ 'is-current': current === s.key }">
          <span class="sy-chip" :class="`sy-chip-${s.tone}`">{{ i + 1 }} · {{ s.title }}</span>
          <span class="text-caption color-ant-text-tertiary">{{ s.desc }}</span>
        </div>
      </template>
    </div>
    <div class="text-caption color-ant-text-tertiary mt-2">
      上网时按这个顺序从上到下逐条检查，<b>先匹配先生效</b>：设备自己的规则永远最优先，可以覆盖节点和全局规则。设备可以在详情页关闭「继承节点规则」或「继承全局规则」。
    </div>
  </div>
</template>

<style scoped>
.sy-mo {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px 8px;
}
.sy-mo-step {
  display: grid;
  gap: 2px;
  padding: 6px 10px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  background: var(--sy-surface);
}
.sy-mo-step.is-current { border-color: var(--sy-accent); box-shadow: 0 0 0 1px var(--sy-accent) inset; }
.sy-mo-arrow { color: var(--sy-faint); }
</style>
