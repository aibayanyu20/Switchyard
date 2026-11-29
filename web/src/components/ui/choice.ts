import type { InjectionKey, Ref } from 'vue'

export type ChoiceValue = string | number | boolean

export interface ChoiceGroupContext {
  value: Ref<ChoiceValue | undefined>
  select: (v: ChoiceValue) => void
  disabled: Ref<boolean>
}

export const CHOICE_GROUP: InjectionKey<ChoiceGroupContext> = Symbol('sy-choice-group')
