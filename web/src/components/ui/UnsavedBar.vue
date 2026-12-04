<script setup lang="ts">
import { ExclamationCircleFilled } from '@antdv-next/icons'
import { nextTick, watch } from 'vue'

/** Sticky 「有 {count} 处修改还没生效」 bar at the bottom of the content (pairs with useDraft). Hidden at count 0. */
const props = withDefaults(defineProps<{ count: number, saving: boolean, saveText?: string }>(), { saveText: '保存并生效' })
const emit = defineEmits<{ undo: [], save: [] }>()

// The bar adds height at the end of the page. If the reader was already at the bottom, follow
// the new bottom so the bar sits below the last card instead of covering it.
watch(() => props.count > 0, (shown, was) => {
  if (!shown || was || typeof window === 'undefined')
    return
  const doc = document.documentElement
  const atBottom = window.innerHeight + window.scrollY >= doc.scrollHeight - 8
  if (atBottom)
    void nextTick(() => window.scrollTo({ top: doc.scrollHeight, behavior: 'smooth' }))
}, { flush: 'pre' })
</script>

<template>
  <Transition name="sy-ub">
    <div v-if="count > 0" class="sy-ub" role="region" aria-label="未保存的修改">
      <span class="sy-ub-text">
        <ExclamationCircleFilled class="sy-ub-icon" aria-hidden="true" />
        有 {{ count }} 处修改还没生效
      </span>
      <span class="sy-ub-actions">
        <a-button :disabled="saving" @click="emit('undo')">撤销修改</a-button>
        <a-button type="primary" :loading="saving" @click="emit('save')">{{ saveText }}</a-button>
      </span>
    </div>
  </Transition>
</template>

<style scoped>
.sy-ub {
  position: sticky;
  bottom: 16px;
  z-index: 20;
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 16px;
  margin-top: 16px;
  padding: 10px 12px 10px 16px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-raised);
  box-shadow: var(--sy-e1);
}
@media (max-width: 767px) {
  .sy-ub { bottom: calc(var(--sy-tabbar-h) + env(safe-area-inset-bottom) + 8px); }
}
.sy-ub-text {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-ub-icon {
  color: var(--sy-warn);
}
.sy-ub-actions {
  display: flex;
  gap: 8px;
  margin-inline-start: auto;
}
.sy-ub-enter-active, .sy-ub-leave-active {
  transition: opacity .15s ease-out, transform .15s ease-out;
}
.sy-ub-enter-from, .sy-ub-leave-to {
  opacity: 0;
  transform: translateY(8px);
}
</style>
