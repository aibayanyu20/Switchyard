<script setup lang="ts">
import type { Finding } from '@/api/types'
import { CloseCircleOutlined, ExclamationCircleOutlined, InfoCircleOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { RouterLink } from 'vue-router'
import { actionLink, applyInput, CATEGORY_LABEL, graphSubject, scopeLabel } from '@/utils/configCheck'

/** one 风险检查 finding: title, subject chip, what happens, 怎么修, actions */
const props = defineProps<{
  finding: Finding
  /** this finding's 一键开启 is running */
  applying?: boolean
  /** hide 在规则走向里看 (no graph tab available) */
  noGraph?: boolean
}>()
const emit = defineEmits<{
  /** 一键开启 (the parent confirms and applies) */
  apply: [f: Finding]
  /** 在规则走向里看 */
  graph: [f: Finding]
}>()

const ICON = { danger: CloseCircleOutlined, warn: ExclamationCircleOutlined, info: InfoCircleOutlined }
const link = computed(() => actionLink(props.finding))
const canApply = computed(() => !!applyInput(props.finding))
/** the server names what the link does (「去看节点」「去旁路由设置」…) */
const linkLabel = computed(() => (props.finding.action?.type === 'link' && props.finding.action.label) || '去修改')
const applyLabel = computed(() => (props.finding.action?.type === 'setting' && props.finding.action.label) || '一键开启')
const canGraph = computed(() => !props.noGraph && !!graphSubject(props.finding.scope))
</script>

<template>
  <article class="rk-item" :class="`is-${finding.severity}`">
    <component :is="ICON[finding.severity] ?? InfoCircleOutlined" class="rk-icon" aria-hidden="true" />
    <div class="min-w-0 grid gap-1">
      <div class="text-body-sm font-500 sy-break">
        {{ finding.title }}
      </div>
      <div class="sy-row flex-wrap gap-1">
        <span class="sy-chip sy-chip-plain">{{ scopeLabel(finding.scope) }}</span>
        <span class="sy-chip">{{ CATEGORY_LABEL[finding.category] ?? finding.category }}</span>
      </div>
      <div v-if="finding.detail" class="text-caption text-sy-muted sy-break">
        {{ finding.detail }}
      </div>
      <div v-if="finding.fix" class="text-caption sy-break">
        <span class="font-500">怎么修：</span>{{ finding.fix }}
      </div>
      <div v-if="link || canApply || canGraph" class="sy-row flex-wrap gap-2 mt-1">
        <a-button v-if="canApply" size="small" type="primary" :loading="applying" @click="emit('apply', finding)">
          {{ applyLabel }}
        </a-button>
        <RouterLink v-if="link" :to="link" custom>
          <template #default="{ navigate, href }">
            <a-button size="small" :href="href" @click.prevent="navigate">
              {{ linkLabel }}
            </a-button>
          </template>
        </RouterLink>
        <a-button v-if="canGraph" size="small" type="link" class="px-0!" @click="emit('graph', finding)">
          在规则走向里看
        </a-button>
      </div>
    </div>
  </article>
</template>

<style scoped>
.rk-item {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 10px;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-left-width: 3px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-surface);
}
.rk-icon { margin-top: 3px; color: var(--sy-muted); }
.rk-item.is-danger { border-left-color: var(--sy-bad); }
.rk-item.is-danger .rk-icon { color: var(--sy-bad); }
.rk-item.is-warn { border-left-color: var(--sy-warn); }
.rk-item.is-warn .rk-icon { color: var(--sy-warn); }
.rk-item.is-info { border-left-color: var(--sy-line-strong); }
</style>
