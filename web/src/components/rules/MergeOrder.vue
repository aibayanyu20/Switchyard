<script setup lang="ts">
import type { RuleContext } from '@/utils/layers'

/** The layers in evaluation order (v0.10: + 外部订阅, v0.11: 前置 / 后置全局); `current` is emphasised (global = both global steps). */
const props = defineProps<{ current?: RuleContext }>()

type Step = 'pre' | RuleContext | 'profile' | 'external' | 'default'
const steps: Array<{ key: Step, title: string, desc: string, tone: string }> = [
  { key: 'pre', title: '前置全局规则', desc: '所有设备都要先过一遍，如拦广告、局域网直连', tone: 'signal' },
  { key: 'device', title: '设备规则', desc: '每台设备自己的规则', tone: 'accent' },
  { key: 'profile', title: '规则方案', desc: '设备选用的方案，没选就跳过', tone: 'accent' },
  { key: 'node', title: '节点规则', desc: '设备默认出口那个节点的规则', tone: 'signal' },
  { key: 'global', title: '后置全局规则', desc: '所有设备共用，设备和节点规则没命中时才看', tone: 'ok' },
  { key: 'external', title: '外部订阅规则', desc: '默认出口来自外部订阅时，用它自带的规则', tone: 'plain' },
  { key: 'default', title: '默认出口', desc: '都没命中时走', tone: 'plain' },
]
const isCurrent = (k: Step) => props.current === k || (props.current === 'global' && k === 'pre')
</script>

<template>
  <div>
    <div class="sy-mo">
      <template v-for="(s, i) in steps" :key="s.key">
        <span v-if="i" class="sy-mo-arrow" aria-hidden="true">→</span>
        <div class="sy-mo-step" :class="{ 'is-current': isCurrent(s.key) }">
          <span class="sy-chip" :class="`sy-chip-${s.tone}`">{{ i + 1 }} · {{ s.title }}</span>
          <span class="text-caption color-ant-text-tertiary">{{ s.desc }}</span>
        </div>
      </template>
    </div>
    <div class="text-caption color-ant-text-tertiary mt-2">
      上网时按这个顺序从上到下逐条检查，<b>先匹配先生效</b>：前置全局规则最先看，设备自己的规则改不了它；设备规则可以覆盖规则方案、节点规则和后置全局规则。设备可以在详情页关闭「继承节点规则」或「继承全局规则」（前置和后置一起关），也可以只让某几条全局规则不用在这台设备上。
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
