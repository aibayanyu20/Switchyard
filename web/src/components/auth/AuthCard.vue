<script setup lang="ts">
import { reactive } from 'vue'
import BrandLogo from '@/components/common/BrandLogo.vue'
import ThemeToggle from '@/components/common/ThemeToggle.vue'

const props = defineProps<{
  title: string
  subtitle: string
  submitText: string
  /** setup mode asks for the password twice and enforces ≥ 8 chars */
  confirm?: boolean
  loading?: boolean
  error?: string
}>()
const emit = defineEmits<{ submit: [password: string] }>()

const model = reactive({ password: '', password2: '' })

const rules = {
  password: [
    { required: true, message: '请输入密码' },
    ...(props.confirm ? [{ min: 8, message: '至少 8 个字符' }] : []),
  ],
  password2: [
    { required: true, message: '请再次输入密码' },
    { validator: async (_: unknown, v: string) => { if (v !== model.password) throw new Error('两次输入不一致') } },
  ],
}

function onFinish() {
  emit('submit', model.password)
}
</script>

<template>
  <div class="min-h-screen flex items-center justify-center p-4 relative">
    <div class="absolute top-3 right-3">
      <ThemeToggle />
    </div>
    <a-card class="w-full max-w-[380px]" variant="borderless">
      <div class="mb-6">
        <BrandLogo :size="24" />
        <h1 class="text-lg font-600 mt-4 mb-1 color-ant-text-heading">
          {{ title }}
        </h1>
        <p class="m-0 text-[13px] color-ant-text-tertiary">
          {{ subtitle }}
        </p>
      </div>
      <a-form layout="vertical" :model="model" :rules="rules" @finish="onFinish">
        <a-form-item name="password" :label="confirm ? '管理员密码' : '密码'">
          <a-input-password v-model:value="model.password" autocomplete="current-password" autofocus />
        </a-form-item>
        <a-form-item v-if="confirm" name="password2" label="确认密码">
          <a-input-password v-model:value="model.password2" autocomplete="new-password" />
        </a-form-item>
        <a-alert v-if="error" type="error" :title="error" show-icon class="mb-4" />
        <a-button type="primary" html-type="submit" block :loading="loading">
          {{ submitText }}
        </a-button>
      </a-form>
    </a-card>
  </div>
</template>
