<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { RuleContext } from '@/utils/layers'
import type { RulePack } from '@/utils/presets'
import { CheckOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useNodesStore } from '@/stores/nodes'
import { packTargetText, resolvePackTarget } from '@/utils/layers'
import { hasPack, RULE_PACKS } from '@/utils/presets'

const props = withDefaults(defineProps<{
  /** current (draft) rule list */
  rules: Rule[]
  /** device: its default outbound; node: this node's ref ("走代理" = this node); global: none */
  defaultOutbound?: OutboundRef
  context?: RuleContext
}>(), { defaultOutbound: undefined, context: 'device' })
const emit = defineEmits<{ add: [pack: RulePack, outbound: OutboundRef] }>()

const nodesStore = useNodesStore()

const added = computed(() => new Set(RULE_PACKS.filter(p => hasPack(props.rules, p)).map(p => p.key)))


/** packs that can be added right away (no node picker) in this context */
const direct = (p: RulePack) => resolvePackTarget(p, props.context, props.defaultOutbound)

/** pack whose node picker is open */
const picking = ref<string | null>(null)
const pickRef = ref<OutboundRef>()

function onAdd(p: RulePack) {
  const target = direct(p)
  if (target) {
    emit('add', p, target)
    return
  }
  pickRef.value = nodesStore.preferredRef(props.defaultOutbound) ?? undefined
  picking.value = p.key
}

function confirmPick(p: RulePack) {
  if (!pickRef.value)
    return
  emit('add', p, pickRef.value)
  picking.value = null
}

/** keep the select dropdown inside the popover so picking an option doesn't close it */
const inParent = (t: HTMLElement) => t.parentElement ?? document.body

function onOpenChange(p: RulePack, open: boolean) {
  if (open)
    onAdd(p)
  else if (picking.value === p.key)
    picking.value = null
}
</script>

<template>
  <div class="sy-packs" role="group" aria-label="常用规则">
    <span class="text-body-sm sy-packs-label">常用：</span>
    <template v-for="p in RULE_PACKS" :key="p.key">
      <a-tooltip v-if="added.has(p.key)" :title="`${p.desc}（已添加）`">
        <span class="sy-pack sy-pack--added">
          <CheckOutlined aria-hidden="true" />{{ p.label }}
        </span>
      </a-tooltip>
      <a-tooltip v-else-if="direct(p)" :title="`${p.desc} · ${packTargetText(p.target, context)}`">
        <button type="button" class="sy-pack" @click="onAdd(p)">
          <PlusOutlined aria-hidden="true" />{{ p.label }}
        </button>
      </a-tooltip>
      <a-popover
        v-else
        trigger="click"
        placement="bottom"
        :open="picking === p.key"
        @open-change="(v: boolean) => onOpenChange(p, v)"
      >
        <template #content>
          <div class="grid gap-2 w-[260px]">
            <div class="text-body-sm">
              「{{ p.label }}」走哪个节点？
            </div>
            <div class="text-caption color-ant-text-tertiary">
              {{ p.desc }}
            </div>
            <template v-if="nodesStore.enabledCount">
              <OutboundSelect v-model:value="pickRef" nodes-only placeholder="选择节点" class="w-full" :get-popup-container="inParent" />
              <div class="flex justify-end gap-2">
                <a-button size="small" @click="picking = null">
                  取消
                </a-button>
                <a-button size="small" type="primary" :disabled="!pickRef" @click="confirmPick(p)">
                  确定添加
                </a-button>
              </div>
            </template>
            <div v-else class="text-body-sm color-ant-text-secondary">
              还没有可用的节点。
              <router-link :to="{ name: 'nodes', query: { import: '1' } }">
                先去导入节点
              </router-link>
            </div>
          </div>
        </template>
        <button type="button" class="sy-pack">
          <PlusOutlined aria-hidden="true" />{{ p.label }}
        </button>
      </a-popover>
    </template>
  </div>
</template>

<style scoped>
.sy-packs {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}
.sy-packs-label {
  color: var(--sy-muted);
}
.sy-pack {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 28px;
  padding: 0 10px;
  border: 1px solid var(--sy-line-strong);
  border-radius: 999px;
  background: var(--sy-surface);
  color: var(--sy-fg);
  font: inherit;
  font-size: 13px;
  cursor: pointer;
  transition: border-color .15s ease-out, color .15s ease-out, background-color .15s ease-out;
}
.sy-pack:hover,
.sy-pack:focus-visible {
  border-color: var(--sy-accent);
  color: var(--sy-accent);
  outline: none;
}
.sy-pack--added {
  border-color: transparent;
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
  cursor: default;
}
.sy-pack--added:hover {
  border-color: transparent;
  color: var(--sy-ok);
}
</style>
