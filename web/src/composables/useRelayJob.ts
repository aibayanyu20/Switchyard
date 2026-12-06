import type { Ref } from 'vue'
import type { RelayJob } from '@/api/types'
import { computed, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { ApiError, relaysApi } from '@/api'
import { useApplyStore } from '@/stores/apply'
import { useRelaysStore } from '@/stores/relays'

/** job ids already reported, shared by every instance polling the same job */
const reported = new Set<string>()

/**
 * Polls GET /api/relays/jobs/{id} while the job runs (every 1 s, every 2 s after a minute).
 * Stops when the job finishes, the id changes or the component unmounts; a 404 marks it expired.
 * A finished job that carries an applyResult (deploy, uninstall+removeRecord) reports it to the
 * apply banner once per job id across all instances, and refreshes the relay.
 */
export function useRelayJob(jobId: Readonly<Ref<string | null>>) {
  const job = shallowRef<RelayJob | null>(null)
  const expired = ref(false)
  const error = ref('')
  const running = computed(() => !!job.value && job.value.status === 'running')
  const apply = useApplyStore()
  const relays = useRelaysStore()

  let timer: ReturnType<typeof setTimeout> | undefined
  let startedAt = 0
  let gen = 0

  function stop() {
    if (timer)
      clearTimeout(timer)
    timer = undefined
  }

  function onFinished(j: RelayJob) {
    if (reported.has(j.id))
      return
    reported.add(j.id)
    if (j.applyResult)
      apply.report(j.applyResult)
    if (j.kind !== 'suggest')
      void relays.refresh(j.relayId)
  }

  async function tick(my: number) {
    const id = jobId.value
    if (!id || my !== gen)
      return
    try {
      const res = await relaysApi.job(id)
      if (my !== gen)
        return
      job.value = res.job
      error.value = ''
      if (res.job.status !== 'running') {
        onFinished(res.job)
        return
      }
    }
    catch (e) {
      if (my !== gen)
        return
      if (e instanceof ApiError && e.status === 404) {
        expired.value = true
        return
      }
      error.value = e instanceof Error ? e.message : String(e)
    }
    const delay = Date.now() - startedAt > 60_000 ? 2000 : 1000
    timer = setTimeout(() => void tick(my), delay)
  }

  watch(jobId, (id) => {
    stop()
    gen++
    expired.value = false
    error.value = ''
    if (!id) {
      job.value = null
      return
    }
    if (job.value?.id !== id)
      job.value = null
    startedAt = Date.now()
    void tick(gen)
  }, { immediate: true })

  /** seed with the job returned by the start call (avoids a blank first second) */
  function seed(j: RelayJob) {
    job.value = j
  }

  async function cancel() {
    const id = jobId.value
    if (!id)
      return
    try {
      const res = await relaysApi.cancelJob(id)
      job.value = res.job
    }
    catch {}
  }

  onBeforeUnmount(() => {
    gen++
    stop()
  })

  /** report a finished job fetched elsewhere (once per id, like a polled one) */
  return { job, running, expired, error, cancel, seed, report: onFinished }
}
