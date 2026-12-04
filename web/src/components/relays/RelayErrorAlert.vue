<script setup lang="ts">
import { computed } from 'vue'
import { useRelaysStore } from '@/stores/relays'
import { formatFingerprint, relayErrorHelp } from '@/utils/relay'
import { serverErrorHelp } from '@/utils/servers'

/** Inline error of a probe / deploy / uninstall with code-specific help. */
const props = defineProps<{
  code?: string
  error: string
  hint?: string
  fingerprint?: string
  expectedFingerprint?: string
  retrusting?: boolean
  /** the login went through another server (连接方式) */
  via?: boolean
  /** the record of the machine, when it exists already */
  selfId?: number
}>()
const emit = defineEmits<{ retrust: [] }>()

const relays = useRelaysStore()
const canVia = computed(() => relays.relays.some(r => r.id !== props.selfId))
const help = computed(() => relayErrorHelp(props.code, props.via, canVia.value) || serverErrorHelp(props.code))
const mismatch = computed(() => props.code === 'host_key_mismatch')
</script>

<template>
  <a-alert type="error" show-icon>
    <template #title>
      <span class="break-words">{{ error }}</span>
    </template>
    <template v-if="hint || help || mismatch || $slots.default" #description>
      <div class="grid gap-2 text-body-sm">
        <div v-if="hint">
          {{ hint }}
        </div>
        <div v-if="help && help !== hint">
          {{ help }}
        </div>
        <template v-if="mismatch">
          <!-- a deploy job's error has the fingerprints only in its message -->
          <div v-if="fingerprint || expectedFingerprint" class="grid gap-1">
            <div>之前信任的指纹：<code class="mono break-all">{{ formatFingerprint(expectedFingerprint) }}</code></div>
            <div>服务器现在返回：<code class="mono break-all">{{ formatFingerprint(fingerprint) }}</code></div>
          </div>
          <div>
            <a-popconfirm
              title="确定重新信任这台服务器？"
              description="只有在你确认服务器重装过系统时才这样做。"
              ok-text="重新信任"
              @confirm="emit('retrust')"
            >
              <a-button size="small" danger :loading="retrusting">
                服务器重装过？重新信任
              </a-button>
            </a-popconfirm>
          </div>
        </template>
        <slot />
      </div>
    </template>
  </a-alert>
</template>
