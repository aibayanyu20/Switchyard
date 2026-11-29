<script setup lang="ts">
import { CheckOutlined } from '@antdv-next/icons'
import { storeToRefs } from 'pinia'
import { computed, onMounted } from 'vue'
import { useOnboardingStore } from '@/stores/onboarding'
import { addressChoices } from './onboarding'

/** One-click server-address choices detected on the server (for publicHost). */
const model = defineModel<string>('value', { default: '' })

const store = useOnboardingStore()
const { addresses, addressesLoading } = storeToRefs(store)
onMounted(() => void store.loadAddresses())

const choices = computed(() => addressChoices(addresses.value?.addresses ?? [], window.location.hostname))
</script>

<template>
  <div>
    <a-spin v-if="addressesLoading && !choices.length" size="small" />
    <div v-else-if="choices.length" class="flex flex-wrap gap-2">
      <a-button
        v-for="c in choices"
        :key="c.value"
        :type="model === c.value ? 'primary' : 'default'"
        :ghost="model === c.value"
        size="small"
        class="h-auto! py-1!"
        @click="model = c.value"
      >
        <template v-if="model === c.value" #icon>
          <CheckOutlined />
        </template>
        <span class="mono">{{ c.label }}</span>
        <span class="text-caption ml-1 opacity-70">{{ c.hint }}</span>
      </a-button>
    </div>
    <div v-else class="text-caption" style="color: var(--sy-faint)">
      没有检测到可用的网卡地址，请在下面手动填写。
    </div>
  </div>
</template>
