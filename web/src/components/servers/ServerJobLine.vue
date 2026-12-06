<script setup lang="ts">
import type { JobKind, Relay, RelayJob } from '@/api/types'
import { CheckCircleFilled, CloseCircleFilled, ExclamationCircleFilled, LoadingOutlined, MinusCircleOutlined } from '@antdv-next/icons'
import { computed, shallowRef, toRef, watch } from 'vue'
import { relaysApi } from '@/api'
import { useRelayJob } from '@/composables/useRelayJob'
import { useNodesStore } from '@/stores/nodes'
import { jobLine, jobLineShort, missedFinish } from '@/utils/serverDetail'

/**
 * v0.31 one line for a server's job on its card / the 部署 card: the current step while it runs,
 * a short result after (seen on this page). The steps live in the progress dialog (ServerJobModal):
 * 「查看进度」 / 「查看详情」 emits `open` with the job id.
 */
const props = defineProps<{
  server: Relay
  /** card / table: one plain 20px line (no panel), so it fits the fixed 20px status slot */
  plain?: boolean
  /** r14 the table's narrow name cell: 「部署中 2/4」 instead of the step title (the full line is the title) */
  compact?: boolean
}>()
const emit = defineEmits<{ open: [jobId: string, kind: JobKind] }>()

const nodesStore = useNodesStore()
const { job, report } = useRelayJob(toRef(() => props.server.activeJobId ?? null))
/** the last job of this server seen finishing here (activeJobId is cleared right after) */
const last = shallowRef<RelayJob | null>(null)
function finished(j: RelayJob) {
  if (j.relayId !== props.server.id || j.status === 'running' || last.value?.id === j.id)
    return
  last.value = j
  // the dialog may be closed: new or removed nodes still show up on the cards
  if (j.status === 'succeeded' && j.kind !== 'suggest')
    void nodesStore.load()
}
watch(job, (j) => {
  if (!j || j.relayId !== props.server.id)
    return
  if (j.status === 'running')
    last.value = null
  else
    finished(j)
})
// activeJobId can be cleared before this line polls the finished job (the dialog's poller or the
// list reload refreshed the server first): fetch it once so the result line still shows
watch(() => props.server.activeJobId ?? null, async (next, prev) => {
  const id = missedFinish(prev, next, last.value?.id)
  if (!id)
    return
  try {
    const { job: j } = await relaysApi.job(id)
    // a new job started meanwhile: that one's line wins
    if (props.server.activeJobId || j.status === 'running')
      return
    report(j)
    finished(j)
  }
  // expired (404) or offline: the server's own status message stays
  catch {}
})
watch(() => props.server.id, () => (last.value = null))

const shown = computed(() => (job.value && job.value.relayId === props.server.id ? job.value : null) ?? last.value)
const lineJob = computed<Pick<RelayJob, 'kind' | 'status' | 'steps' | 'error'> | null>(() => shown.value ?? (props.server.activeJobId ? { kind: 'deploy', status: 'running', steps: [], error: '' } : null))
const line = computed(() => jobLine(lineJob.value, props.server.statusMessage))
const text = computed(() => (props.compact ? jobLineShort(lineJob.value) : line.value?.text) ?? '')
const ICON = { running: LoadingOutlined, ok: CheckCircleFilled, warn: ExclamationCircleFilled, bad: CloseCircleFilled, muted: MinusCircleOutlined } as const

function open() {
  // before the first poll answers the kind is unknown: no button (an uninstall must not be
  // shown, or retried, as a deploy)
  if (shown.value)
    emit('open', shown.value.id, shown.value.kind)
}
</script>

<template>
  <div v-if="line" class="sy-jl text-body-sm" :class="[`sy-jl--${line.tone}`, { 'sy-jl-plain': plain, 'sy-jl-compact': compact }]" role="status">
    <component :is="ICON[line.tone]" class="sy-jl-icon" :spin="line.tone === 'running'" aria-hidden="true" />
    <span class="sy-jl-text" :title="line.text">{{ text }}</span>
    <a-button v-if="shown" type="link" size="small" class="sy-jl-btn" @click="open">
      {{ line.action }}
    </a-button>
  </div>
</template>

<style scoped>
.sy-jl {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  padding: 6px 4px 6px 10px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
}
.sy-jl-icon { flex: none; }
/* the card's status slot and the table's name cell: one 20px line, no panel */
.sy-jl-plain {
  gap: 4px;
  height: 20px;
  padding: 0;
  background: none;
  border-radius: 0;
}
.sy-jl-plain .sy-jl-btn { padding: 0 0 0 4px !important; }
.sy-jl--running .sy-jl-icon { color: var(--sy-accent); }
.sy-jl--ok .sy-jl-icon { color: var(--sy-ok); }
.sy-jl--warn .sy-jl-icon { color: var(--sy-warn); }
.sy-jl--bad .sy-jl-icon { color: var(--sy-bad); }
.sy-jl--muted .sy-jl-icon { color: var(--sy-faint); }
.sy-jl-text {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
  text-overflow: ellipsis;
  color: var(--sy-fg);
}
.sy-jl--bad .sy-jl-text { color: var(--sy-bad); }
/* the short line: 「查看进度」 right after 「部署中 2/4」, not at the cell's far end */
.sy-jl-compact .sy-jl-text { flex: 0 1 auto; }
.sy-jl-btn {
  flex: none;
  height: 20px;
  padding: 0 6px !important;
}
</style>
