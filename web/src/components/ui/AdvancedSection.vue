<script setup lang="ts">
import { RightOutlined } from '@antdv-next/icons'
import { ref, useId, watch } from 'vue'

/** 「高级设置」 chevron collapse; open state per key in sessionStorage (sy-adv:<key>). */
const props = withDefaults(defineProps<{
  storageKey: string
  title?: string
  /** e.g. number of fields / non-default values inside */
  count?: number
}>(), { title: '高级设置' })

const KEY = `sy-adv:${props.storageKey}`
function read(): boolean {
  try {
    return sessionStorage.getItem(KEY) === '1'
  }
  catch {
    return false
  }
}
const open = ref(read())
watch(open, (v) => {
  try {
    sessionStorage.setItem(KEY, v ? '1' : '0')
  }
  catch {}
})
const bodyId = useId()
defineExpose({ open: () => (open.value = true) })
</script>

<template>
  <div class="sy-adv">
    <button type="button" class="sy-adv-toggle text-body-sm" :aria-expanded="open" :aria-controls="bodyId" @click="open = !open">
      <RightOutlined class="sy-adv-chev" :class="{ 'sy-adv-chev--open': open }" aria-hidden="true" />
      <span>{{ title }}</span>
      <span v-if="count" class="sy-adv-count">{{ count }}</span>
    </button>
    <div v-show="open" :id="bodyId" class="sy-adv-body">
      <slot />
    </div>
  </div>
</template>

<style scoped>
.sy-adv {
  min-width: 0;
}
.sy-adv-toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 4px 0;
  border: 0;
  background: none;
  color: var(--sy-muted);
  font-weight: 500;
  cursor: pointer;
}
.sy-adv-toggle:hover {
  color: var(--sy-fg);
}
.sy-adv-chev {
  font-size: 10px;
  transition: transform .2s ease-out;
}
.sy-adv-chev--open {
  transform: rotate(90deg);
}
.sy-adv-count {
  padding: 0 6px;
  border-radius: 999px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 12px;
  line-height: 18px;
}
.sy-adv-body {
  margin-top: 12px;
  padding-inline-start: 16px;
  border-inline-start: 2px solid var(--sy-line);
}
</style>
