<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import type { Basics } from '@/components/onboarding/onboarding'
import { shallowRef } from 'vue'

/** Step 1 of the add-device wizard: 这台设备是什么. */
const model = defineModel<Basics>({ required: true })
const emit = defineEmits<{ next: [] }>()

const formRef = shallowRef<FormInstance>()
const rules = {
  name: [{ required: true, whitespace: true, message: '给这台设备起个名字，方便以后认出它' }, { max: 64, message: '最多 64 个字符' }],
  username: [{ pattern: /^[a-z0-9][a-z0-9_-]{1,31}$/, message: '小写字母/数字开头，2–32 位，可含 _ -' }],
  password: [{ pattern: /^[\x21-\x39\x3B-\x3F\x41-\x7E]{4,64}$/, message: '4–64 位可见 ASCII，不能含 : @ 和空格' }],
}

async function validate(): Promise<boolean> {
  try {
    await formRef.value?.validate()
    return true
  }
  catch {
    return false
  }
}

defineExpose({ validate })
</script>

<template>
  <a-form ref="formRef" layout="vertical" :model="model" :rules="rules" @submit.prevent>
    <a-form-item name="name" label="名称" extra="随便起，只是给你自己看的。">
      <a-input v-model:value="model.name" :placeholder="model.access === 'gateway' ? '例如：客厅电视 / 我的 iPhone / 书房电脑' : '例如：开发机 / 爬虫 VM / 测试服务器'" :maxlength="64" autofocus @press-enter="emit('next')" />
    </a-form-item>
    <a-form-item name="note" label="备注（可选）">
      <a-input v-model:value="model.note" :placeholder="model.access === 'gateway' ? '例如：小米电视 4A' : '例如：放在 ESXi 上的 Ubuntu 22.04'" />
    </a-form-item>
    <div v-if="model.access === 'gateway'" class="text-[12.5px] color-ant-text-tertiary">
      旁路由设备按 IP{{ model.sourceMacs.length ? ' / MAC' : '' }} 识别：<span class="mono">{{ [...model.sourceIps, ...model.sourceMacs].join('、') }}</span>，不需要用户名密码。
    </div>
    <a-collapse v-else ghost size="small" :items="[{ key: 'adv', label: '高级：自定义用户名 / 密码（一般不用改）' }]">
      <template #contentRender>
        <div class="text-[12.5px] color-ant-text-tertiary mb-3">
          不填会自动生成：用户名根据名称生成，密码随机 16 位。之后在设备详情里随时能看到和复制。
        </div>
        <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
          <a-form-item name="username" label="用户名">
            <a-input v-model:value="model.username" class="mono" placeholder="自动生成" autocomplete="off" />
          </a-form-item>
          <a-form-item name="password" label="密码">
            <a-input v-model:value="model.password" class="mono" placeholder="自动生成" autocomplete="off" />
          </a-form-item>
        </div>
        <a-form-item name="access" label="默认展示的连接方式" extra="SOCKS5 和 HTTP 用同一个端口、同一套账号，两种都能用；这里只影响页面上优先展示哪种。" class="mb-0">
          <a-radio-group v-model:value="model.access" option-type="button">
            <a-radio-button value="socks5">
              SOCKS5
            </a-radio-button>
            <a-radio-button value="http">
              HTTP
            </a-radio-button>
          </a-radio-group>
        </a-form-item>
      </template>
    </a-collapse>
  </a-form>
</template>
