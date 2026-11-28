<script setup lang="ts">
import { computed, ref } from 'vue'
import { useAction } from '@/composables/useAsync'
import { useOnboardingStore } from '@/stores/onboarding'
import AddressChoices from './AddressChoices.vue'
import { publicHostProblem } from './onboarding'

/** Pick (or type) the address devices use to reach this server, and save it. */
const props = defineProps<{ initial?: string, /** show a 取消 button (editing an existing value) */ cancellable?: boolean }>()
const emit = defineEmits<{ saved: [host: string], cancel: [] }>()

const store = useOnboardingStore()
const host = ref(props.initial ?? '')

const problem = computed(() => publicHostProblem(host.value))
const canSave = computed(() => !!host.value.trim() && !problem.value)

const { pending, exec } = useAction(async () => {
  await store.savePublicHost(host.value)
  emit('saved', host.value.trim())
})
</script>

<template>
  <div class="grid gap-3">
    <div>
      <div class="text-[13px] color-ant-text-secondary mb-2">
        检测到本服务器的地址（点一下即可选中，一般选“内网”那个）：
      </div>
      <AddressChoices v-model:value="host" />
    </div>
    <div class="flex flex-wrap gap-2 items-center">
      <a-input
        v-model:value="host"
        class="mono max-w-[320px]"
        placeholder="或手动填写，例如 192.168.10.2 / proxy.example.com"
        allow-clear
        :status="problem ? 'error' : undefined"
        @press-enter="canSave && exec()"
      />
      <a-button type="primary" :loading="pending" :disabled="!canSave" @click="exec()">
        保存
      </a-button>
      <a-button v-if="cancellable" @click="emit('cancel')">
        取消
      </a-button>
    </div>
    <div v-if="problem" class="text-[13px] color-ant-error -mt-1">
      {{ problem }}
    </div>
  </div>
</template>
