<script setup lang="ts">
import type { OutboundRef, RuleMatch, UserRuleSet } from '@/api/types'
import type { CondGroup } from '@/utils/ruleTree'
import { computed, ref, watch } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import ChoiceCard from '@/components/ui/ChoiceCard.vue'
import ChoiceCardGroup from '@/components/ui/ChoiceCardGroup.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { matchToTree, MAX_INLINE_RULES, newGroup, newRow, RULE_SET_NAME_RE, treeToInlineRules } from '@/utils/ruleTree'
import RuleBuilder from './RuleBuilder.vue'

/** Add / edit one 我的规则集 entry: a subscribed .srs/.json URL or self-written conditions. */
const props = defineProps<{
  /** null = new */
  set: UserRuleSet | null
  /** names already used by other sets */
  taken: readonly string[]
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ save: [set: UserRuleSet] }>()

const kind = ref<'remote' | 'inline'>('remote')
const name = ref('')
const label = ref('')
const url = ref('')
const format = ref<'' | 'binary' | 'source'>('')
const detourMode = ref<'follow' | 'pick'>('follow')
const detour = ref<OutboundRef | undefined>()
const interval = ref('')
const note = ref('')
const tree = ref<CondGroup>(newGroup())
const submitted = ref(false)

/** an inline set matches when any of its rules does: several rules = groups joined by 或者 */
function rulesToTree(rules: RuleMatch[] | undefined): CondGroup {
  if (!rules?.length)
    return newGroup([newRow('domainSuffix')])
  if (rules.length === 1)
    return matchToTree(rules[0])
  return matchToTree({ logical: { mode: 'or', rules } })
}

watch(open, (v) => {
  if (!v)
    return
  const s = props.set
  kind.value = s?.kind ?? 'remote'
  name.value = s?.name ?? ''
  label.value = s?.label ?? ''
  url.value = s?.url ?? ''
  format.value = s?.format ?? ''
  detour.value = s?.detour || undefined
  detourMode.value = s?.detour ? 'pick' : 'follow'
  interval.value = s?.updateInterval ?? ''
  note.value = s?.note ?? ''
  tree.value = rulesToTree(s?.rules)
  submitted.value = false
}, { immediate: true })

const formatOptions = [
  { value: '', label: '自动判断（按网址后缀）' },
  { value: 'binary', label: '二进制（.srs）' },
  { value: 'source', label: '源文件（.json）' },
]
const intervalOptions = [
  { value: '', label: '每天（默认）' },
  { value: '12h', label: '每 12 小时' },
  { value: '6h', label: '每 6 小时' },
  { value: '1h', label: '每小时' },
  { value: '7d', label: '每周' },
]

const inline = computed(() => treeToInlineRules(tree.value))

const problems = computed(() => {
  const p: string[] = []
  const n = name.value.trim()
  if (!RULE_SET_NAME_RE.test(n))
    p.push('名称只能用小写字母、数字、- 和 _，以字母或数字开头，最多 32 个字符')
  else if (n.startsWith('builtin-'))
    p.push('builtin- 开头的名称留给内置规则库，请换一个')
  else if (props.taken.includes(n))
    p.push(`已经有名为「${n}」的规则集了`)
  if ([...label.value].length > 64)
    p.push('显示名最多 64 个字符')
  if (kind.value === 'remote') {
    if (!/^https?:\/\/\S+$/i.test(url.value.trim()))
      p.push('请填写以 http:// 或 https:// 开头的网址')
    else if (url.value.trim().length > 2048)
      p.push('网址太长')
    if (detourMode.value === 'pick' && !detour.value)
      p.push('请选择下载时走哪条线路')
  }
  else {
    p.push(...inline.value.problems)
  }
  return p
})

function submit() {
  submitted.value = true
  if (problems.value.length)
    return
  const base: UserRuleSet = { name: name.value.trim(), kind: kind.value }
  if (label.value.trim())
    base.label = label.value.trim()
  if (note.value.trim())
    base.note = note.value.trim()
  if (kind.value === 'remote') {
    base.url = url.value.trim()
    if (format.value)
      base.format = format.value
    if (detourMode.value === 'pick' && detour.value)
      base.detour = detour.value
    if (interval.value)
      base.updateInterval = interval.value
  }
  else {
    base.rules = inline.value.rules
  }
  // v0.11: keep the 我的规则库 grouping of an edited set
  const prev = props.set
  if (prev?.group) {
    base.group = prev.group
    base.order = prev.order
    base.suggest = prev.suggest
    base.origin = prev.origin
  }
  emit('save', base)
}
defineExpose({ close: () => (open.value = false) })
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="set ? '编辑规则集' : '添加规则集'" :width="760">
    <div class="sy-rse">
      <ChoiceCardGroup v-model="kind" :columns="2" aria-label="规则集来源">
        <ChoiceCard value="remote" title="订阅一个网址（.srs/.json）" description="用别人维护好的列表（广告、流媒体等），会定期自动更新" />
        <ChoiceCard value="inline" title="自己写" description="直接写域名、IP、端口等，保存在 Switchyard 里" />
      </ChoiceCardGroup>

      <a-form layout="vertical" class="sy-rse-grid" @submit.prevent>
        <a-form-item label="显示名" class="mb-0!">
          <a-input v-model:value="label" placeholder="例如：广告列表" :maxlength="64" />
        </a-form-item>
        <a-form-item label="名称（规则里引用用）" required class="mb-0!" :extra="set ? '已有规则集不能改名' : '小写字母、数字、- 和 _'">
          <a-input v-model:value="name" class="mono" placeholder="ads" :disabled="!!set" :maxlength="32" />
        </a-form-item>
      </a-form>

      <a-form v-if="kind === 'remote'" layout="vertical" @submit.prevent>
        <a-form-item label="网址" required class="mb-3!">
          <a-input v-model:value="url" class="mono" placeholder="https://example.com/rules/ads.srs" />
        </a-form-item>
        <div class="sy-rse-grid">
          <a-form-item label="文件格式" class="mb-3!">
            <a-select v-model:value="format" :options="formatOptions" />
          </a-form-item>
          <a-form-item label="多久更新一次" class="mb-3!">
            <a-select v-model:value="interval" :options="intervalOptions" />
          </a-form-item>
        </div>
        <a-form-item label="下载规则集时走哪条线路" class="mb-0!">
          <a-radio-group v-model:value="detourMode" class="mb-2">
            <a-radio value="follow">
              跟随系统设置
            </a-radio>
            <a-radio value="pick">
              指定线路
            </a-radio>
          </a-radio-group>
          <OutboundSelect v-if="detourMode === 'pick'" v-model:value="detour" no-block :warn-dead="false" class="w-full max-w-[360px]" />
          <div class="text-caption color-ant-text-tertiary mt-1">
            「跟随系统设置」= 系统设置 → 规则集下载出口。国内访问 GitHub 慢时选一个节点。
          </div>
        </a-form-item>
      </a-form>

      <RuleBuilder v-else v-model:tree="tree" headless :max-groups="MAX_INLINE_RULES" title="规则集里包含（满足任意一组就算命中）" />

      <a-form layout="vertical" @submit.prevent>
        <a-form-item label="备注" class="mb-0!">
          <a-input v-model:value="note" placeholder="可选" :maxlength="200" />
        </a-form-item>
      </a-form>

      <a-alert v-if="submitted && problems.length" type="error" show-icon title="请修正以下问题">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="p in problems" :key="p">
              {{ p }}
            </li>
          </ul>
        </template>
      </a-alert>
    </div>
    <template #footer>
      <a-button @click="open = false">
        取消
      </a-button>
      <a-button type="primary" @click="submit">
        保存
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-rse { display: grid; gap: 16px; min-width: 0; }
.sy-rse-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 0 12px;
}
@media (max-width: 640px) {
  .sy-rse-grid { grid-template-columns: minmax(0, 1fr); gap: 12px; }
}
</style>
