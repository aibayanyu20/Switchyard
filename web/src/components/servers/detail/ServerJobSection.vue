<script setup lang="ts">
import type { JobKind, Relay, RelayCredentials } from '@/api/types'
import { computed, ref, shallowRef, useTemplateRef, watch } from 'vue'
import ServerJobLine from '@/components/servers/ServerJobLine.vue'
import ServerJobModal from '@/components/servers/ServerJobModal.vue'
import { formatTime } from '@/utils/format'
import { serverDeployLabel } from '@/utils/serverDetail'

/**
 * 部署 card of the server page. v0.31: the steps run in the progress dialog (ServerJobModal, the
 * same one 我的服务器 uses); the card keeps one line for the current step / the result with
 * 「查看进度」, plus the last deploy / check. Closing the dialog never cancels the job.
 * `mode` (exposed): idle = no dialog, confirm = asking, run = the dialog shows a job.
 */
const props = defineProps<{ server: Relay }>()

const open = ref(false)
const kind = ref<JobKind>('deploy')
const adopt = ref(false)
const confirmed = ref(false)
/** typed a moment ago in 接管旧安装 and not saved: dropped when the dialog closes */
const creds = shallowRef<RelayCredentials | null>(null)
/** set when the dialog reopens a job from the line */
const jobId = ref<string | null>(null)
const modal = useTemplateRef<InstanceType<typeof ServerJobModal>>('modal')

/** Open the dialog: with `confirmed` the job starts right away, else the short confirmation comes first */
function start(k: 'deploy' | 'uninstall', opts: { adoptLegacy?: boolean, confirmed?: boolean, credentials?: RelayCredentials | null } = {}) {
  kind.value = k
  adopt.value = !!opts.adoptLegacy
  creds.value = opts.credentials ?? null
  confirmed.value = !!opts.confirmed
  jobId.value = null
  open.value = true
}
/** 「查看进度」 / 「查看详情」: the dialog on a job that runs (or just finished) */
function show(id: string, k: JobKind) {
  kind.value = k
  confirmed.value = true
  jobId.value = id
  open.value = true
}
watch(open, (v) => {
  if (!v)
    creds.value = null
})
// another server: the old one's 接管 flag must not leak into a retry here
watch(() => props.server.id, () => (adopt.value = false))

const mode = computed<'idle' | 'confirm' | 'run'>(() => (!open.value ? 'idle' : modal.value?.started ? 'run' : 'confirm'))

defineExpose({ start, show, mode })
</script>

<template>
  <div class="grid gap-3">
    <ServerJobLine :server="server" @open="show" />
    <dl v-if="server.deployedAt || server.lastCheckAt" class="sy-jd text-body-sm">
      <template v-if="server.deployedAt">
        <dt>上次部署</dt>
        <dd>{{ formatTime(server.deployedAt) }}</dd>
      </template>
      <template v-if="server.lastCheckAt">
        <dt>上次检测</dt>
        <dd>{{ formatTime(server.lastCheckAt) }}</dd>
      </template>
    </dl>
    <div v-if="!server.deployedAt && !server.activeJobId" class="text-body-sm text-sy-muted">
      还没部署：点「{{ serverDeployLabel(server) }}」把服务装到服务器上。
    </div>
    <div v-if="server.statusMessage && !server.activeJobId" class="text-body-sm text-sy-warn sy-break">
      {{ server.statusMessage }}
    </div>
    <a-button block :type="!server.deployedAt || server.pendingDeploy ? 'primary' : 'default'" :disabled="!!server.activeJobId" @click="start('deploy')">
      {{ serverDeployLabel(server) }}
    </a-button>
    <ServerJobModal
      ref="modal"
      v-model:open="open"
      :server="server"
      :kind="kind"
      :confirmed="confirmed"
      :adopt-legacy="adopt"
      :credentials="creds"
      :job-id="jobId"
    />
  </div>
</template>

<style scoped>
.sy-jd {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr);
  gap: 4px 12px;
  margin: 0;
}
.sy-jd dt { color: var(--sy-muted); }
.sy-jd dd { margin: 0; color: var(--sy-fg); }
</style>
