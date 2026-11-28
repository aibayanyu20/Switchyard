<script setup lang="ts">
import type { OutboundRef, Rule } from '@/api/types'
import type { PackTarget, RulePack } from '@/utils/presets'
import { CheckOutlined, PlusOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import { useNodesStore } from '@/stores/nodes'
import { hasPack, packOutbound, RULE_PACKS } from '@/utils/presets'

const props = defineProps<{
  /** current (draft) rule list */
  rules: Rule[]
  defaultOutbound: OutboundRef
}>()
const emit = defineEmits<{ add: [pack: RulePack, outbound: OutboundRef] }>()

const nodesStore = useNodesStore()

const added = computed(() => new Set(RULE_PACKS.filter(p => hasPack(props.rules, p)).map(p => p.key)))

const TARGET: Record<PackTarget, { text: string, color: string }> = {
  direct: { text: '直连', color: 'default' },
  block: { text: '拦截', color: 'error' },
  proxy: { text: '走代理', color: 'processing' },
}

/** pack whose node picker is open */
const picking = ref<string | null>(null)
const pickRef = ref<OutboundRef>()

function onAdd(p: RulePack) {
  if (p.target !== 'proxy') {
    emit('add', p, packOutbound(p, 'direct'))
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
  <div class="sy-packs">
    <div v-for="p in RULE_PACKS" :key="p.key" class="sy-pack" :class="{ 'is-added': added.has(p.key) }">
      <div class="flex items-center gap-2 min-w-0">
        <span class="font-500 text-[13.5px] truncate">{{ p.label }}</span>
        <a-tag :color="TARGET[p.target].color" :bordered="false" class="m-0! text-[11px]">
          {{ TARGET[p.target].text }}
        </a-tag>
      </div>
      <div class="text-[12px] color-ant-text-tertiary leading-[18px] flex-1">
        {{ p.desc }}
      </div>
      <div>
        <a-button v-if="added.has(p.key)" size="small" type="text" disabled class="px-0!">
          <template #icon>
            <CheckOutlined />
          </template>
          已添加
        </a-button>
        <a-button v-else-if="p.target !== 'proxy'" size="small" @click="onAdd(p)">
          <template #icon>
            <PlusOutlined />
          </template>
          添加
        </a-button>
        <a-popover
          v-else
          trigger="click"
          placement="bottom"
          :open="picking === p.key"
          @open-change="(v: boolean) => onOpenChange(p, v)"
        >
          <template #content>
            <div class="grid gap-2 w-[260px]">
              <div class="text-[13px]">
                「{{ p.label }}」走哪个节点？
              </div>
              <template v-if="nodesStore.enabledCount">
                <OutboundSelect v-model:value="pickRef" nodes-only placeholder="选择节点" class="w-full" :get-popup-container="inParent" />
                <div class="text-[12px] color-ant-text-tertiary">
                  已帮你选好：设备当前使用的节点，或测速最快的节点。
                </div>
                <div class="flex justify-end gap-2">
                  <a-button size="small" @click="picking = null">
                    取消
                  </a-button>
                  <a-button size="small" type="primary" :disabled="!pickRef" @click="confirmPick(p)">
                    确定添加
                  </a-button>
                </div>
              </template>
              <div v-else class="text-[12.5px] color-ant-text-secondary">
                还没有可用的节点。
                <router-link :to="{ name: 'nodes', query: { import: '1' } }">
                  先去导入节点
                </router-link>
              </div>
            </div>
          </template>
          <a-button size="small">
            <template #icon>
              <PlusOutlined />
            </template>
            添加
          </a-button>
        </a-popover>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sy-packs {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 8px;
}
.sy-pack {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 10px 12px;
  border: 1px solid var(--sy-line);
  border-radius: 8px;
  background: var(--sy-surface);
  transition: border-color .15s;
}
.sy-pack:hover { border-color: var(--sy-accent); }
.sy-pack.is-added { background: var(--sy-sunken); border-color: transparent; }
</style>
