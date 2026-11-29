<script setup lang="ts">
import type { ChoiceValue } from './choice'
import { provide, ref, toRef } from 'vue'
import { CHOICE_GROUP } from './choice'

/**
 * Radio group of ChoiceCards: v-model, role=radiogroup, arrow keys move + select
 * (disabled cards are skipped). columns: 1 = stacked, 2 = two columns from 640px.
 */
const props = withDefaults(defineProps<{
  ariaLabel?: string
  columns?: 1 | 2 | 3
  disabled?: boolean
}>(), { columns: 1, disabled: false })

const model = defineModel<ChoiceValue | undefined>()
const emit = defineEmits<{ change: [value: ChoiceValue] }>()
const root = ref<HTMLElement>()

function select(v: ChoiceValue) {
  if (props.disabled)
    return
  if (model.value !== v) {
    model.value = v
    emit('change', v)
  }
}

provide(CHOICE_GROUP, { value: model, select, disabled: toRef(props, 'disabled') })

function onKeydown(e: KeyboardEvent) {
  const keys = ['ArrowDown', 'ArrowRight', 'ArrowUp', 'ArrowLeft', 'Home', 'End']
  if (!keys.includes(e.key) || !root.value)
    return
  const radios = [...root.value.querySelectorAll<HTMLElement>('[role="radio"]:not([aria-disabled="true"])')]
  if (!radios.length)
    return
  e.preventDefault()
  const cur = radios.indexOf(document.activeElement as HTMLElement)
  let next = cur
  if (e.key === 'Home')
    next = 0
  else if (e.key === 'End')
    next = radios.length - 1
  else if (e.key === 'ArrowDown' || e.key === 'ArrowRight')
    next = (cur + 1) % radios.length
  else
    next = (cur - 1 + radios.length) % radios.length
  radios[next]!.focus()
  radios[next]!.click()
}
</script>

<template>
  <div
    ref="root"
    role="radiogroup"
    class="sy-ccg"
    :class="`sy-ccg--${columns}`"
    :aria-label="ariaLabel"
    :aria-disabled="disabled || undefined"
    @keydown="onKeydown"
  >
    <slot />
  </div>
</template>

<style scoped>
.sy-ccg {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
}
@media (min-width: 640px) {
  .sy-ccg--2 { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .sy-ccg--3 { grid-template-columns: repeat(3, minmax(0, 1fr)); }
}
</style>
