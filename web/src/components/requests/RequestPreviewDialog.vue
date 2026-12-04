<script setup lang="ts">
import type { RequestChange } from '@/api'
import type { RequestDecision } from '@/utils/requests'
import { WarningOutlined } from '@antdv-next/icons'
import { computed, watch } from 'vue'
import { ApiError, requestsApi } from '@/api'
import LoadError from '@/components/ui/LoadError.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useAction, useAsync } from '@/composables/useAsync'
import { scopeReach, scopeTitle } from '@/utils/requests'

/** v0.25: what the collected decisions change, then one apply for all of them. */
const props = defineProps<{
  decisions: RequestDecision[]
  exitName: (target: string, profileId?: number) => string
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ remove: [key: string], applied: [done: RequestDecision[]] }>()

const { data, loading, error, run } = useAsync(() => requestsApi.preview(props.decisions.map(d => d.item)))
const save = useAction(async () => {
  const sent = props.decisions
  await requestsApi.apply(sent.map(d => d.item))
  open.value = false
  emit('applied', sent)
})

// also after one was taken out below; `data` refers to the decisions by index
watch([open, () => props.decisions], ([v]) => {
  if (!v || save.pending.value)
    return
  data.value = undefined
  if (props.decisions.length)
    void run()
  else
    open.value = false
})
const problems = computed(() => (error.value instanceof ApiError ? error.value.problems : []))
const warned = computed(() => data.value?.changes.some(c => c.items.some(i => i.warning)))
const exit = (c: RequestChange, t: string) => props.exitName(t, c.scope === 'profile' ? c.id : undefined)
</script>

<template>
  <ResponsiveDialog v-model:open="open" title="确认后一起生效" :width="640" :before-close="() => !save.pending.value">
    <a-skeleton v-if="loading && !data" active />
    <div v-else-if="error || !data" class="sy-rqp">
      <LoadError compact :framed="false" title="现在还不能保存" :message="problems.join('；') || (error instanceof Error ? error.message : null)" :loading="loading" @retry="run()" />
      <section class="sy-rqp-list">
        <div class="font-500">
          等待生效的选择
        </div>
        <ul>
          <li v-for="d in decisions" :key="d.key">
            <div class="sy-rqp-row">
              <span class="mono sy-break">{{ d.item.host }}</span>
              <a-button type="link" size="small" class="sy-rqp-remove" :aria-label="`移除 ${d.item.host}`" @click="emit('remove', d.key)">
                移除
              </a-button>
            </div>
            <div class="text-caption text-sy-muted sy-break">
              {{ d.text }}
            </div>
          </li>
        </ul>
      </section>
    </div>
    <div v-else class="sy-rqp">
      <section v-for="c in data.changes" :key="`${c.scope}${c.id ?? ''}`" class="sy-rqp-list">
        <div class="font-500 sy-break">
          {{ scopeTitle(c) }}
        </div>
        <div class="text-caption text-sy-muted">
          影响：{{ scopeReach(c) }}
        </div>
        <ul>
          <li v-for="i in c.items" :key="i.item">
            <div class="sy-rqp-row">
              <span class="mono sy-break">{{ i.host }}</span>
              <span class="text-sy-muted">→ {{ exit(c, i.outbound) }}</span>
              <a-button v-if="decisions[i.item]" type="link" size="small" class="sy-rqp-remove" :disabled="save.pending.value" :aria-label="`移除 ${i.host}`" @click="emit('remove', decisions[i.item]!.key)">
                移除
              </a-button>
            </div>
            <div class="text-caption text-sy-muted">
              {{ i.exact ? '只有这个域名' : '包括子域名' }} · 放进规则「{{ i.note }}」
            </div>
            <div v-if="i.warning" class="text-caption sy-rqp-warn">
              <WarningOutlined /> {{ i.warning }}
            </div>
          </li>
        </ul>
      </section>
      <div class="text-body-sm text-sy-muted">
        {{ warned ? '带提醒的规则也可以保存，但在改掉前面的规则之前不起作用。' : '' }}生效时正在用的连接可能会断开一下，几秒后恢复。
      </div>
    </div>
    <template #footer>
      <a-button :disabled="save.pending.value" @click="open = false">
        返回修改
      </a-button>
      <a-button type="primary" :disabled="!data || loading" :loading="save.pending.value" @click="save.exec()">
        保存并生效
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rqp { display: grid; gap: 16px; }
.sy-rqp-list { display: grid; gap: 4px; min-width: 0; }
.sy-rqp-list ul { margin: 6px 0 0; padding: 0; list-style: none; display: grid; gap: 8px; }
.sy-rqp-list li { padding: 8px 10px; border-radius: var(--sy-radius-md); background: var(--sy-sunken); min-width: 0; }
.sy-rqp-row { display: flex; flex-wrap: wrap; gap: 2px 10px; }
.sy-rqp-remove { height: auto; margin-left: auto; padding: 0; }
.sy-rqp-warn { color: var(--sy-warn); }
</style>
