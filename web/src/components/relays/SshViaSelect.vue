<script setup lang="ts">
import type { SshViaSelf } from '@/utils/sshVia'
import { computed, onMounted } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { SSH_VIA_HELP, sshViaOptions, sshViaUsers } from '@/utils/sshVia'

/**
 * 「连接方式」 of a server (form item): value 0 = 直接连接; otherwise one of 我的服务器 whose saved SSH
 * login is used to reach it. Hidden while there is no other server.
 */
const props = defineProps<{ self: SshViaSelf }>()
const model = defineModel<number>('value', { required: true })

const relays = useRelaysStore()
onMounted(() => { void relays.ensure() })

const options = computed(() => sshViaOptions(relays.relays, props.self, model.value))
const hint = computed(() => options.value.find(o => o.value === model.value)?.hint)
/** others connect through this one: it must stay 直接连接 */
const users = computed(() => (props.self.id ? sshViaUsers(relays.relays, props.self.id) : []))
</script>

<template>
  <a-form-item
    v-if="options.length > 1"
    label="连接方式"
    :validate-status="hint ? 'warning' : undefined"
    :help="hint ? `不能经由这台服务器连接：${hint}` : undefined"
    :extra="users.length ? `「${users.join('、')}」正经由这台服务器连接，所以它只能直接连接` : SSH_VIA_HELP"
  >
    <a-select v-model:value="model" class="w-full" :options="options" :disabled="!!users.length && !model" aria-label="连接方式" popup-match-select-width>
      <template #optionRender="{ option }">
        <div class="flex items-center justify-between gap-3">
          <span class="truncate" :class="{ 'color-ant-text-tertiary': option.data?.disabled }">{{ option.label }}</span>
          <span v-if="option.data?.hint" class="text-caption color-ant-text-tertiary shrink-0">{{ option.data.hint }}</span>
        </div>
      </template>
    </a-select>
  </a-form-item>
</template>
