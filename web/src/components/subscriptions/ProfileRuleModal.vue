<script setup lang="ts">
import type { ProfileRule } from '@/api/types'
import type { CondGroup } from '@/utils/ruleTree'
import { computed, ref, watch } from 'vue'
import RuleBuilder from '@/components/rules/RuleBuilder.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useRelaysStore } from '@/stores/relays'
import { useRuleSetsStore } from '@/stores/ruleSets'
import { useSubscriptionsStore } from '@/stores/subscriptions'
import { describeCondition } from '@/utils/rules'
import { emptyGroupIds, matchToTree, newGroup, newRow, treeToMatch } from '@/utils/ruleTree'
import { subTargetLabel } from '@/utils/subscriptions'
import SubTargetSelect from './SubTargetSelect.vue'

/** One rule of a 规则方案: the shared condition builder + a subscription target. */
const props = withDefaults(defineProps<{
  rule: Omit<ProfileRule, 'id'> | null
  /** v0.17 自定义分组 of the profile (rule targets) */
  groups?: readonly { id: number, name: string }[]
}>(), { groups: () => [] })
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ save: [rule: Omit<ProfileRule, 'id'>] }>()

const ruleSets = useRuleSetsStore()
const relays = useRelaysStore()
const subs = useSubscriptionsStore()
const tree = ref<CondGroup>(newGroup())
const target = ref<string>('proxy')
const note = ref('')
const enabled = ref(true)
const submitted = ref(false)

watch(open, (v) => {
  if (!v)
    return
  const r = props.rule
  tree.value = r ? matchToTree(r.match) : newGroup([newRow('domainSuffix')])
  target.value = r?.target ?? 'proxy'
  note.value = r?.note ?? ''
  enabled.value = r?.enabled ?? true
  submitted.value = false
  void ruleSets.ensure()
}, { immediate: true })

const known = computed(() => (ruleSets.loaded ? ruleSets.ruleSets.map(s => s.name) : undefined))
const checked = computed(() => treeToMatch(tree.value, { ruleSets: known.value }))
const errorIds = computed(() => (submitted.value && checked.value.problems.length ? emptyGroupIds(tree.value) : []))
const names = { server: (id: number) => relays.byId(id)?.name, ext: subs.extName, group: (id: number) => props.groups.find(g => g.id === id)?.name }
const sentence = computed(() => checked.value.match
  ? `${describeCondition(checked.value.match, ruleSets.label)}，走「${subTargetLabel(target.value, names)}」`
  : '')

function submit() {
  submitted.value = true
  if (!checked.value.match || !target.value)
    return
  emit('save', { enabled: enabled.value, match: checked.value.match, target: target.value as ProfileRule['target'], note: note.value.trim() })
  open.value = false
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" :title="rule ? '编辑规则' : '添加规则'" :width="760" top>
    <div class="sy-stack">
      <RuleBuilder v-model:tree="tree" :error-ids="errorIds" />
      <section class="grid gap-2">
        <div class="text-body-sm font-500">
          然后走
        </div>
        <SubTargetSelect v-model:value="target" :groups="groups" />
        <div class="text-caption text-sy-faint">
          「节点选择」让对方在客户端里自己选节点；「自动选择」自动用最快的节点{{ groups.length ? '；选「分组」就走你在本方案里建的分组' : '' }}
        </div>
      </section>
      <a-form layout="vertical" class="sy-prm-meta" @submit.prevent>
        <a-form-item label="备注" class="mb-0!">
          <a-input v-model:value="note" placeholder="可选，例如「AI 服务」" :maxlength="100" />
        </a-form-item>
        <a-form-item label="启用" class="mb-0!">
          <a-switch v-model:checked="enabled" />
        </a-form-item>
      </a-form>
      <div v-if="sentence" class="sy-prm-sentence text-body-sm">
        <span class="text-sy-faint">这条规则的意思：</span>{{ sentence }}
      </div>
      <a-alert v-if="submitted && checked.problems.length" type="error" show-icon title="请修正以下问题">
        <template #description>
          <ul class="m-0 pl-4">
            <li v-for="p in checked.problems" :key="p">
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
        {{ rule ? '确定' : '添加规则' }}
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-prm-meta {
  display: grid;
  grid-template-columns: minmax(0, 1fr) auto;
  gap: 12px;
  align-items: end;
}
.sy-prm-sentence {
  padding: 10px 12px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-accent-soft);
  overflow-wrap: anywhere;
}
</style>
