<script setup lang="ts">
import { CheckCircleFilled } from '@antdv-next/icons'
import { computed, ref, watch } from 'vue'
import { ApiError, serversApi } from '@/api'
import { useNodesStore } from '@/stores/nodes'
import { useRelaysStore } from '@/stores/relays'
import { relayRouteChoices, routeDoneLines, routeNodes } from '@/utils/addNode'
import { relayCardState } from '@/utils/relay'
import { isExitServer, MAX_VIA_EXTRAS, relayRouteBody, serverErrorHelp, viaRelaysLabel } from '@/utils/servers'

/**
 * 添加节点 › 给服务器多加一条中转线路 (v0.31): pick an exit, then a relay. With a primary relay the
 * pick becomes an 额外中转 (PUT viaExtraIds, appended): one more 「· 经 X」 node per protocol;
 * without one it becomes the primary (「经过哪台中转」). The dialog renders the footer.
 */
const emit = defineEmits<{ leave: [] }>()

const relaysStore = useRelaysStore()
const nodesStore = useNodesStore()
void nodesStore.ensure()

const exits = computed(() => relaysStore.relays.filter(r => isExitServer(r)))
const exitOptions = computed(() => exits.value.map(r => ({ value: r.id, label: `${r.name}（${viaRelaysLabel(r) || '直接连接'}）` })))
const exitId = ref<number | undefined>()
watch(exitOptions, (o) => {
  if (exitId.value === undefined && o.length === 1)
    exitId.value = o[0]!.value
}, { immediate: true })
const exit = computed(() => relaysStore.byId(exitId.value))

const route = computed(() => (exit.value ? relayRouteChoices(exit.value, relaysStore.relays) : { mode: 'extra' as const, choices: [] }))
const relayOptions = computed(() => route.value.choices.map(r => ({ value: r.id, label: `${r.name}（${relayCardState(r).pill}）` })))
const relayId = ref<number | undefined>()
/** 'primary': every node of the exit changes route, so it takes a tick of its own */
const rerouteOk = ref(false)
watch(exitId, () => {
  relayId.value = undefined
  rerouteOk.value = false
  error.value = null
})
watch(relayId, () => {
  rerouteOk.value = false
})
const relay = computed(() => relaysStore.byId(relayId.value))
const relayWarn = computed(() => {
  const r = relay.value
  if (!r)
    return ''
  const st = relayCardState(r)
  return st.status === 'ok' ? '' : `「${r.name}」现在是「${st.pill}」，等它正常运行后，经过它的节点才能用。`
})
/** why nothing can be chosen ('' = something can) */
const emptyText = computed(() => {
  if (!exit.value || route.value.choices.length)
    return ''
  if (route.value.mode === 'primary')
    return '还没有别的开启了中转功能的服务器。先在「我的服务器」里添加一台中转机（用途选「只当中转机」），再回来。'
  if ((exit.value.viaExtraIds ?? []).length >= MAX_VIA_EXTRAS)
    return `「${exit.value.name}」已经有 ${MAX_VIA_EXTRAS} 条额外中转了，不能再加。`
  return `开启了中转功能的服务器都已经是「${exit.value.name}」的中转了。`
})

// ---- save ----
const busy = ref(false)
const error = ref<{ code: string, error: string, items: string[] } | null>(null)
const done = ref<{ exitId: number, lines: string[], names: string[] } | null>(null)
const canSubmit = computed(() => !busy.value && !done.value && !!exit.value && !!relay.value && (route.value.mode === 'extra' || rerouteOk.value))
/** the footer button */
const submitLabel = computed(() => (route.value.mode === 'primary' && relay.value ? `改为经过「${relay.value.name}」` : '加上这条线路'))

async function submit() {
  const e = exit.value
  const r = relay.value
  if (!e || !r || !canSubmit.value)
    return
  const mode = route.value.mode
  busy.value = true
  error.value = null
  try {
    const res = await serversApi.update(e.id, relayRouteBody(e, r.id))
    relaysStore.upsert(res.server)
    try {
      await nodesStore.load()
    }
    catch {}
    const names = routeNodes(nodesStore.nodes, e.id, r.id, mode).map(n => n.name)
    done.value = { exitId: e.id, names, lines: routeDoneLines(mode, res.server, r, names) }
  }
  catch (err) {
    const api = err instanceof ApiError ? err : null
    error.value = { code: api?.code ?? '', error: err instanceof Error ? err.message : String(err), items: api?.problems ?? [] }
  }
  finally {
    busy.value = false
  }
}

defineExpose({ canSubmit, busy, done, submit, submitLabel })
</script>

<template>
  <div v-if="done" class="grid gap-3">
    <div class="flex items-start gap-3">
      <CheckCircleFilled class="text-sy-ok sy-arr-icon mt-0.5" />
      <div class="min-w-0 grid gap-1.5">
        <div class="text-title">
          已加上这条中转线路
        </div>
        <ul v-if="done.names.length" class="m-0 pl-4 text-body-sm">
          <li v-for="n in done.names" :key="n">
            {{ n }}
          </li>
        </ul>
        <div v-for="l in done.lines" :key="l" class="text-body-sm text-sy-muted">
          {{ l }}
        </div>
      </div>
    </div>
    <div>
      <RouterLink :to="{ name: 'server', params: { id: String(done.exitId) }, query: { section: 'protocols' } }" @click="emit('leave')">
        去服务器页面看「经过哪台中转」 ›
      </RouterLink>
    </div>
  </div>
  <div v-else class="grid gap-4">
    <div v-if="!exits.length" class="text-body-sm text-sy-muted">
      还没有带出口协议的服务器。先在「我的服务器」里添加一台，或在服务器页面「添加出口协议」。
    </div>
    <template v-else>
      <div class="grid gap-1.5">
        <div class="text-body font-500">
          哪台服务器（出口）
        </div>
        <a-select v-model:value="exitId" class="w-full" placeholder="选择服务器" :options="exitOptions" aria-label="选择出口服务器" />
      </div>
      <div v-if="exit" class="grid gap-1.5">
        <div class="text-body font-500">
          {{ route.mode === 'primary' ? '经过哪台中转' : '再经过哪台中转' }}
        </div>
        <div class="text-caption text-sy-muted">
          <template v-if="route.mode === 'primary'">
            「{{ exit.name }}」现在直接连接，还没有中转，所以不会多出新节点：选的这台会成为它的中转（「经过哪台中转」），它现有的节点都改为先连这台，再由它转到「{{ exit.name }}」。
          </template>
          <template v-else>
            「{{ exit.name }}」现在{{ viaRelaysLabel(exit) }}。再加一台后，它的每个协议多一个名字后面带「· 经 那台的名字」的节点，可以手动选；原来的节点不变，自动选择和「整台服务器」仍然只用主中转。
          </template>
        </div>
        <div v-if="emptyText" class="text-body-sm text-sy-warn">
          {{ emptyText }}
        </div>
        <a-select v-else v-model:value="relayId" class="w-full" placeholder="选择中转机" :options="relayOptions" aria-label="选择中转机" />
        <div v-if="relayWarn" class="text-caption text-sy-warn">
          {{ relayWarn }}
        </div>
        <a-alert v-if="relay && route.mode === 'primary'" type="warning" show-icon>
          <template #title>
            <a-checkbox v-model:checked="rerouteOk">
              我知道：「{{ exit.name }}」现有的节点都会改为先经过「{{ relay.name }}」，用着它们的设备、规则和订阅都会跟着改道
            </a-checkbox>
          </template>
        </a-alert>
        <div v-if="relay && route.mode === 'extra'" class="text-caption text-sy-faint">
          经过 Switchyard 上网的设备立即就能用；订阅要等「{{ relay.name }}」自动重新部署一次（保存了 SSH 凭据会自动进行），然后更新订阅。「{{ exit.name }}」的安全组如果只放行了主中转的 IP，也要放行「{{ relay.name }}」的 IP。
        </div>
      </div>
    </template>

    <a-alert v-if="error" type="error" show-icon :title="error.error">
      <template v-if="error.items.length || serverErrorHelp(error.code)" #description>
        <div class="text-body-sm grid gap-1">
          <span v-if="serverErrorHelp(error.code)">{{ serverErrorHelp(error.code) }}</span>
          <ul v-if="error.items.length" class="m-0 pl-4">
            <li v-for="x in error.items" :key="x">
              {{ x }}
            </li>
          </ul>
        </div>
      </template>
    </a-alert>
  </div>
</template>

<style scoped>
.sy-arr-icon { font-size: 22px; }
</style>
