<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import { reactive, shallowRef } from 'vue'
import { authApi } from '@/api'
import { useAction } from '@/composables/useAsync'
import { feedback } from '@/utils/feedback'

const formRef = shallowRef<FormInstance>()
const model = reactive({ old: '', next: '', confirm: '' })

const rules = {
  old: [{ required: true, message: '请输入当前密码' }],
  next: [{ required: true, message: '请输入新密码' }, { min: 8, message: '至少 8 个字符' }],
  confirm: [
    { required: true, message: '请再次输入新密码' },
    { validator: async (_: unknown, v: string) => { if (v !== model.next) throw new Error('两次输入不一致') } },
  ],
}

const { pending, exec } = useAction(async () => {
  await authApi.changePassword(model.old, model.next)
  feedback.message.success('管理员密码已修改')
  model.old = ''
  model.next = ''
  model.confirm = ''
  formRef.value?.resetFields?.()
})
</script>

<template>
  <a-form ref="formRef" layout="vertical" :model="model" :rules="rules" class="max-w-[360px]" @finish="exec()">
    <a-form-item name="old" label="当前密码">
      <a-input-password v-model:value="model.old" autocomplete="current-password" />
    </a-form-item>
    <a-form-item name="next" label="新密码">
      <a-input-password v-model:value="model.next" autocomplete="new-password" />
    </a-form-item>
    <a-form-item name="confirm" label="确认新密码">
      <a-input-password v-model:value="model.confirm" autocomplete="new-password" />
    </a-form-item>
    <a-button type="primary" html-type="submit" :loading="pending">
      修改密码
    </a-button>
  </a-form>
</template>
