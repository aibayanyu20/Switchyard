<script setup lang="ts">
import type { RequestLogRow } from '@/api/types'
import { ExclamationCircleFilled } from '@antdv-next/icons'
import { computed } from 'vue'
import ConnRoute from '@/components/connections/ConnRoute.vue'
import { logResultView } from '@/utils/connections'

/**
 * v0.32 a 请求日志 row's result: 「走」 + the 线路 (node with 「经 X」), 「直连」, 「拦截」 (red), and
 * for a failed one a 「失败：连接超时」 chip (sing-box's own text in its tooltip).
 */
const props = defineProps<{ row: RequestLogRow }>()
const v = computed(() => logResultView(props.row))
const proxied = computed(() => props.row.route.kind === 'node' || props.row.route.kind === 'relay')
</script>

<template>
  <span class="sy-rr">
    <span v-if="proxied" class="sy-rr-go">走</span>
    <ConnRoute :route="row.route" class="sy-rr-route" />
    <a-tooltip v-if="v.failed" :title="v.failed.tip">
      <span class="sy-chip sy-rr-fail" tabindex="0">
        <ExclamationCircleFilled class="sy-rr-i" aria-hidden="true" />{{ v.failed.text }}
      </span>
    </a-tooltip>
  </span>
</template>

<style scoped>
.sy-rr {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  max-width: 100%;
  min-width: 0;
  vertical-align: middle;
}
.sy-rr-go {
  flex: none;
  color: var(--sy-faint);
}
.sy-rr-route { flex: 0 1 auto; }
.sy-rr-fail {
  flex: 0 1 auto;
  /* amber text is below AA on the light theme: the icon carries the colour (like the 节点 page) */
  background: var(--sy-warn-soft);
  color: var(--sy-fg);
  min-width: 64px;
  line-height: 20px;
}
.sy-rr-i { font-size: 12px; color: var(--sy-warn); }
</style>
