<script setup lang="ts">
import { computed, onMounted } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { NEW_GROUP_OPTION } from '@/utils/ruleExit'
import { isExitServer } from '@/utils/servers'
import { subTargetOptions } from '@/utils/subscriptions'

/**
 * Where a subscription rule sends traffic: 节点选择 / 自动选择 / 直连 / 拒绝 / 丢弃 /
 * 某台服务器 / 某个外部订阅. `allowAuto` adds 「自动」 ('' = the default guess).
 * v0.17: `groups` = the rule profile's 自定义分组 (listed after 节点选择 / 自动选择).
 * v0.18: `allowNewGroup` adds a last option 「＋ 新建分组…」 that emits `createGroup`
 * (the value is not changed; the 规则方案 page sets it once the new group is done).
 */
const props = withDefaults(defineProps<{
  allowAuto?: boolean
  /** hide one external subscription (its own groups cannot point to itself) */
  excludeExt?: number
  size?: 'small' | 'middle'
  placeholder?: string
  /** label of the '' option */
  autoLabel?: string
  /** v0.17 自定义分组 of the profile */
  groups?: readonly { id: number, name: string }[]
  /** v0.18 offer 「＋ 新建分组…」 */
  allowNewGroup?: boolean
}>(), { allowAuto: false, excludeExt: 0, size: 'middle', placeholder: '选择', autoLabel: undefined, groups: () => [], allowNewGroup: false })
const model = defineModel<string>('value', { required: true })
const emit = defineEmits<{ createGroup: [] }>()
const value = computed({
  get: () => model.value,
  set: (v: string) => {
    if (v === NEW_GROUP_OPTION)
      emit('createGroup')
    else model.value = v
  },
})

const relays = useRelaysStore()
const subs = useSubscriptionsStore()
onMounted(() => {
  void relays.ensure()
  void subs.ensureExternals()
})

const options = computed(() => {
  const opts = subTargetOptions(
    relays.relays.filter(isExitServer).map(r => ({ id: r.id, name: r.name })),
    subs.externals.filter(e => e.id !== props.excludeExt).map(e => ({ id: e.id, name: e.name })),
    { auto: props.allowAuto, autoLabel: props.autoLabel, groups: props.groups },
  )
  // v0.17: a group that no longer exists still shows a readable label
  const v = model.value
  if (/^group:\d+$/.test(v) && !props.groups.some(g => `group:${g.id}` === v))
    opts.push({ label: '已删除', options: [{ label: '已删除的分组', value: v }] })
  if (props.allowNewGroup)
    opts.push({ label: '新建', options: [{ label: '＋ 新建分组…', value: NEW_GROUP_OPTION }] })
  return opts
})
</script>

<!-- Width by utility classes: scoped CSS never reaches an a-select (its root has no scope id).
     The popup is at least 320px so long names stay readable when the select itself is narrow. -->
<template>
  <a-select
    v-model:value="value"
    :options="options"
    :size="size"
    :placeholder="placeholder"
    show-search
    option-filter-prop="label"
    :popup-match-select-width="320"
    class="w-full max-w-[320px]"
  />
</template>
