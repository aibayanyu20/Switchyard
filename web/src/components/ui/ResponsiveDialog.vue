<script setup lang="ts">
import { useMediaQuery } from '@/composables/useMediaQuery'

/**
 * Modal on desktop; full-screen bottom sheet below 768px (long multi-step flows).
 * `beforeClose` (optional) can veto closing via the × / mask / Esc, e.g. useLeaveGuard's
 * confirmDiscard. Same props as the old components/relays/ResponsiveDialog.vue, plus beforeClose.
 */
const props = withDefaults(defineProps<{
  title: string
  width?: number
  maskClosable?: boolean
  beforeClose?: () => boolean | Promise<boolean>
  /** desktop: pin the modal near the top so it grows downward (content that changes height
   *  — wizards, builders — would otherwise make a centered modal jump under the pointer) */
  top?: boolean
}>(), { width: 720, maskClosable: false, top: false })
const open = defineModel<boolean>('open', { required: true })
const mobile = useMediaQuery('(max-width: 767px)')

async function onUpdate(v: boolean) {
  if (!v && props.beforeClose && !(await props.beforeClose()))
    return
  open.value = v
}
</script>

<template>
  <a-drawer
    v-if="mobile"
    :open="open"
    :title="title"
    size="100%"
    placement="bottom"
    destroy-on-hidden
    :mask-closable="maskClosable"
    root-class="sy-sheet"
    @update:open="onUpdate"
  >
    <slot />
    <template v-if="$slots.footer" #footer>
      <div class="sy-rd-foot">
        <slot name="footer" />
      </div>
    </template>
  </a-drawer>
  <a-modal
    v-else
    :open="open"
    :title="title"
    :width="width"
    :mask-closable="maskClosable"
    destroy-on-hidden
    :centered="!top"
    :style="top ? { top: '48px', paddingBottom: '48px' } : undefined"
    @update:open="onUpdate"
  >
    <slot />
    <template #footer>
      <div v-if="$slots.footer" class="sy-rd-foot">
        <slot name="footer" />
      </div>
    </template>
  </a-modal>
</template>

<style scoped>
.sy-rd-foot {
  display: flex;
  flex-wrap: wrap;
  justify-content: flex-end;
  align-items: center;
  gap: 8px;
}
</style>

<style>
.sy-sheet .ant-drawer-content {
  border-radius: 14px 14px 0 0;
}
.sy-sheet .ant-drawer-footer {
  padding-bottom: calc(12px + env(safe-area-inset-bottom));
}
</style>
