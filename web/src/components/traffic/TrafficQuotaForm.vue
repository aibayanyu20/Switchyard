<script setup lang="ts">
import type { QuotaFormValue } from '@/utils/traffic'
import { PlusOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import { MAX_WARN_PERCENTS, normalizeWarnPercents, periodFor, periodLabel, quotaFormProblem, TRAFFIC_MODE_OPTIONS } from '@/utils/traffic'

/**
 * v0.16 流量额度 (shared by the server table modal, the server drawer and the host dialog):
 * 计费方式 (入站+出站合计 / 仅出站 / 仅入站), 每月额度, 重置日 (with the current period) and 提醒阈值.
 * The parent saves; `problem` (exposed) is '' when the value is valid.
 */
const model = defineModel<QuotaFormValue>({ required: true })
withDefaults(defineProps<{ compact?: boolean }>(), { compact: false })

const dayOptions = Array.from({ length: 28 }, (_, i) => ({ label: `每月 ${i + 1} 日`, value: i + 1 }))
const period = computed(() => {
  const p = periodFor(model.value.resetDay)
  return periodLabel(p.start, p.end)
})
const problem = computed(() => quotaFormProblem(model.value))

function patch(p: Partial<QuotaFormValue>) {
  model.value = { ...model.value, ...p }
}

// ---- 提醒阈值 tags ----
const adding = ref<number | null>(null)
const addError = ref('')
function addThreshold() {
  const v = adding.value
  if (v === null || v === undefined)
    return
  const next = normalizeWarnPercents([...model.value.warnPercents, Math.round(v)])
  if (!next.ok) {
    addError.value = model.value.warnPercents.includes(Math.round(v)) ? '这个阈值已经有了' : next.error
    return
  }
  addError.value = ''
  adding.value = null
  patch({ warnPercents: next.value })
}
function removeThreshold(t: number) {
  addError.value = ''
  patch({ warnPercents: model.value.warnPercents.filter(x => x !== t) })
}
const lastThreshold = computed(() => model.value.warnPercents[model.value.warnPercents.length - 1])

defineExpose({ problem })
</script>

<template>
  <div class="sy-tqf" :class="{ 'sy-tqf--compact': compact }">
    <div class="sy-tqf-field">
      <div class="sy-tqf-label">
        计费方式
        <InfoTip text="入站 = 下载到服务器的流量，出站 = 从服务器发出的流量。Google Cloud 等只对出站收费，选仅出站" />
      </div>
      <a-segmented
        :value="model.trafficMode"
        :options="TRAFFIC_MODE_OPTIONS as any"
        :block="compact"
        @update:value="(v: any) => patch({ trafficMode: v })"
      />
      <div class="sy-tqf-help">
        {{ model.trafficMode === 'out' ? '只统计从服务器发出的流量，下载到服务器的不算' : model.trafficMode === 'in' ? '只统计下载到服务器的流量，发出去的不算' : '下载和发出的流量加在一起算' }}
      </div>
    </div>

    <div class="sy-tqf-grid">
      <div class="sy-tqf-field">
        <label class="sy-tqf-label" for="sy-tqf-quota">每月额度</label>
        <a-space-compact block class="max-w-[220px]">
          <a-input-number
            id="sy-tqf-quota"
            :value="model.quotaGb || null"
            :min="0"
            :max="1000000"
            :precision="0"
            placeholder="不限"
            class="flex-1 min-w-0"
            @update:value="(v: any) => patch({ quotaGb: Math.max(0, Math.round(Number(v) || 0)) })"
          />
          <a-space-addon>GB</a-space-addon>
        </a-space-compact>
        <div class="sy-tqf-help">
          留空或 0 = 不限（不提醒）
        </div>
      </div>
      <div class="sy-tqf-field">
        <label class="sy-tqf-label" for="sy-tqf-day">重置日</label>
        <a-select
          id="sy-tqf-day"
          :value="model.resetDay"
          :options="dayOptions"
          class="w-full max-w-[220px]"
          @update:value="(v: any) => patch({ resetDay: Number(v) || 1 })"
        />
        <div class="sy-tqf-help">
          每月这一天 0 点（UTC）开始新的计费周期<template v-if="period">
            · 本期 <span class="mono">{{ period }}</span>
          </template>
        </div>
      </div>
    </div>

    <div class="sy-tqf-field" :class="{ 'sy-tqf-muted': !model.quotaGb }">
      <div class="sy-tqf-label">
        提醒阈值
        <InfoTip text="用到这些百分比时提醒你；最后一个算「严重」。用完（100%）和「按目前速度会超额」也会提醒" />
      </div>
      <div class="sy-row flex-wrap">
        <a-tag
          v-for="t in model.warnPercents"
          :key="t"
          closable
          :color="t === lastThreshold ? 'error' : 'warning'"
          class="m-0! mono"
          @close.prevent="removeThreshold(t)"
        >
          {{ t }}%
        </a-tag>
        <span v-if="!model.warnPercents.length" class="text-body-sm text-sy-faint">不提前提醒，只在用完时提醒</span>
        <template v-if="model.warnPercents.length < MAX_WARN_PERCENTS">
          <a-space-compact size="small">
            <a-input-number
              v-model:value="adding"
              :min="1"
              :max="99"
              :precision="0"
              placeholder="如 90"
              class="w-[76px]!"
              aria-label="新的提醒阈值（百分比）"
              @press-enter="addThreshold"
            />
            <a-space-addon>%</a-space-addon>
            <a-button :disabled="adding === null" @click="addThreshold">
              <template #icon>
                <PlusOutlined />
              </template>
              添加
            </a-button>
          </a-space-compact>
        </template>
      </div>
      <div v-if="addError" class="sy-tqf-help text-sy-bad!" role="alert">
        {{ addError }}
      </div>
      <div v-else-if="!model.quotaGb" class="sy-tqf-help">
        填上每月额度后才会提醒
      </div>
    </div>

    <div v-if="problem" class="text-body-sm text-sy-bad" role="alert">
      {{ problem }}
    </div>
  </div>
</template>

<style scoped>
.sy-tqf { display: grid; gap: 16px; min-width: 0; }
.sy-tqf-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
}
.sy-tqf--compact .sy-tqf-grid { grid-template-columns: minmax(0, 1fr); }
@media (max-width: 575px) {
  .sy-tqf-grid { grid-template-columns: minmax(0, 1fr); }
}
.sy-tqf-field { display: grid; gap: 6px; min-width: 0; }
.sy-tqf-label {
  font-size: 14px;
  line-height: 22px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-tqf-help {
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-muted);
}
.sy-tqf-muted .sy-row { opacity: .7; }
</style>
