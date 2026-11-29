<script setup lang="ts">
import type { Component } from 'vue'
import type { ChoiceValue } from './choice'
import { computed, inject } from 'vue'
import { CHOICE_GROUP } from './choice'

/**
 * Radio card. Inside a ChoiceCardGroup the group's v-model decides `selected`; standalone,
 * pass `selected` and listen to `select`. A disabled card shows `disabledReason` instead of
 * the description.
 */
const props = withDefaults(defineProps<{
  value: ChoiceValue
  title: string
  description?: string
  icon?: Component
  /** small pill after the title, e.g. 推荐 */
  badge?: string
  disabled?: boolean
  disabledReason?: string
  selected?: boolean
}>(), { disabled: false, selected: undefined })

const emit = defineEmits<{ select: [value: ChoiceValue] }>()
const group = inject(CHOICE_GROUP, null)

const isSelected = computed(() => props.selected ?? (group ? group.value.value === props.value : false))
const isDisabled = computed(() => props.disabled || !!group?.disabled.value)
// roving tabindex: the selected card (or every card while none is selected) is tabbable
const tabindex = computed(() => {
  if (isDisabled.value)
    return -1
  if (!group || group.value.value === undefined || group.value.value === null)
    return 0
  return isSelected.value ? 0 : -1
})

function choose() {
  if (isDisabled.value)
    return
  group?.select(props.value)
  emit('select', props.value)
}
</script>

<template>
  <div
    role="radio"
    class="sy-cc"
    :class="{ 'sy-cc--on': isSelected, 'sy-cc--off': isDisabled }"
    :aria-checked="isSelected"
    :aria-disabled="isDisabled || undefined"
    :tabindex="tabindex"
    @click="choose"
    @keydown.space.prevent="choose"
    @keydown.enter.prevent="choose"
  >
    <span class="sy-cc-radio" aria-hidden="true" />
    <span v-if="icon" class="sy-cc-icon" aria-hidden="true">
      <component :is="icon" />
    </span>
    <span class="sy-cc-text">
      <span class="sy-cc-title">
        <span>{{ title }}</span>
        <span v-if="badge" class="sy-cc-badge">{{ badge }}</span>
      </span>
      <span v-if="isDisabled && disabledReason" class="text-body-sm sy-cc-desc sy-cc-reason">{{ disabledReason }}</span>
      <span v-else-if="description" class="text-body-sm sy-cc-desc">{{ description }}</span>
      <slot />
    </span>
  </div>
</template>

<style scoped>
.sy-cc {
  display: flex;
  align-items: flex-start;
  gap: 12px;
  min-width: 0;
  padding: 14px 16px;
  border: 1px solid var(--sy-line-strong);
  border-radius: var(--sy-radius-lg);
  background: var(--sy-surface);
  cursor: pointer;
  transition: border-color .15s ease-out, background-color .15s ease-out, box-shadow .15s ease-out;
  outline: none;
}
.sy-cc:hover:not(.sy-cc--off) {
  border-color: var(--sy-accent);
}
.sy-cc:focus-visible {
  box-shadow: 0 0 0 3px var(--sy-accent-soft);
  border-color: var(--sy-accent);
}
.sy-cc--on {
  border-color: var(--sy-accent);
  background: var(--sy-accent-soft);
  box-shadow: 0 0 0 1px var(--sy-accent) inset;
}
.sy-cc--off {
  cursor: not-allowed;
  opacity: .6;
  background: var(--sy-sunken);
}
.sy-cc-radio {
  flex: none;
  width: 16px;
  height: 16px;
  margin-top: 3px;
  border: 1.5px solid var(--sy-line-strong);
  border-radius: 999px;
  background: var(--sy-surface);
  transition: border-color .15s ease-out, border-width .15s ease-out;
}
.sy-cc--on .sy-cc-radio {
  border: 5px solid var(--sy-accent);
}
.sy-cc-icon {
  flex: none;
  display: grid;
  place-items: center;
  width: 32px;
  height: 32px;
  border-radius: var(--sy-radius-md);
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 16px;
}
.sy-cc--on .sy-cc-icon {
  background: var(--sy-surface);
  color: var(--sy-accent);
}
.sy-cc-text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}
.sy-cc-title {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 6px;
  font-weight: 600;
  color: var(--sy-fg);
}
.sy-cc-badge {
  padding: 0 6px;
  border-radius: var(--sy-radius-sm);
  background: var(--sy-ok-soft);
  color: var(--sy-ok);
  font-size: 12px;
  line-height: 18px;
  font-weight: 500;
}
.sy-cc-desc {
  color: var(--sy-muted);
}
.sy-cc-reason {
  color: var(--sy-warn);
}
</style>
