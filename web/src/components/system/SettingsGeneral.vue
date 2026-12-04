<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import { nextTick, onMounted, shallowRef, useTemplateRef, watch } from 'vue'
import AddressChoices from '@/components/onboarding/AddressChoices.vue'
import { publicHostProblem } from '@/components/onboarding/onboarding'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import InfoTip from '@/components/ui/InfoTip.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import UnsavedBar from '@/components/ui/UnsavedBar.vue'
import { useApplyStore } from '@/stores/apply'
import { usePrefsStore } from '@/stores/prefs'
import { isLoopbackListen } from '@/utils/device'
import { feedback } from '@/utils/feedback'
import { flashField, RECOMMENDED_MIRROR, useSettingsDraft } from './settingsModel'

/** 系统设置 · 常用: 服务器地址, 代理端口 (监听地址 under 高级), 下载加速, 显示高级功能. */
const props = defineProps<{ focus?: string }>()
const emit = defineEmits<{ dirtyChange: [dirty: boolean] }>()

const applyStore = useApplyStore()
const prefs = usePrefsStore()
const { draft, dirty, count, saving, reset, commit, loaded, failed, load } = useSettingsDraft()
watch(dirty, v => emit('dirtyChange', v), { immediate: true })

const formRef = shallowRef<FormInstance>()
const advRef = useTemplateRef<InstanceType<typeof AdvancedSection>>('adv')
const rootRef = useTemplateRef<HTMLElement>('root')

onMounted(async () => {
  await load()
  await nextTick()
  if (props.focus) {
    if (props.focus === 'proxyListen')
      advRef.value?.open()
    await nextTick()
    flashField(rootRef.value, props.focus === 'proxyPort' ? 'port' : props.focus)
  }
})

const rules = {
  proxyListen: [{ required: true, message: '请输入监听地址' }],
  proxyPort: [{ required: true, message: '请输入端口' }],
  githubMirror: [{
    validator: async (_rule: unknown, value: string) => {
      const v = (value ?? '').trim()
      if (!v)
        return
      let ok = false
      try {
        ok = new URL(v).protocol === 'https:' && v.endsWith('/')
      }
      catch {}
      if (!ok)
        throw new Error(`必须是以 / 结尾的 https 地址，例如 ${RECOMMENDED_MIRROR}`)
    },
  }],
  publicHost: [{
    validator: async (_rule: unknown, value: string) => {
      const problem = publicHostProblem(value ?? '')
      if (problem)
        throw new Error(problem)
    },
  }],
}

async function save() {
  try {
    await formRef.value?.validate()
  }
  catch {
    feedback.message.error('有填写不对的地方，改好后再保存')
    return
  }
  try {
    await commit()
    feedback.message.success(applyStore.savedText('设置'))
  }
  catch {}
}

defineExpose({ dirty, reset })
</script>

<template>
  <div ref="root" class="sy-stack">
    <SectionCard v-if="failed" title="读取设置失败">
      <a-button @click="load">
        重试
      </a-button>
    </SectionCard>
    <SectionCard v-else-if="!loaded" :loading="true">
      <a-skeleton active />
    </SectionCard>
    <a-form v-else ref="formRef" layout="vertical" :model="draft" :rules="rules" class="sy-stack" @submit.prevent>
      <SectionCard title="设备怎么连到 Switchyard" description="这些地址和端口会填进设备的接入说明里">
        <div data-focus="publicHost">
          <a-form-item name="publicHost" class="mb-4">
            <template #label>
              <span class="sy-row">服务器地址 <InfoTip text="设备连接本服务器时用的 IP 或域名。设备和服务器在同一个局域网就选内网地址。" /></span>
            </template>
            <a-input v-model:value="draft.publicHost" class="mono" placeholder="192.168.1.10 或 proxy.example.com" allow-clear />
            <div class="mt-2">
              <AddressChoices v-model:value="draft.publicHost" />
            </div>
          </a-form-item>
        </div>
        <div data-focus="port" class="sy-narrow-field">
          <a-form-item name="proxyPort" label="代理端口" extra="代理账号（SOCKS5 / HTTP）都用这个端口" class="mb-2">
            <a-input-number v-model:value="draft.proxyPort" :min="1" :max="65535" class="w-full!" />
          </a-form-item>
        </div>
        <AdvancedSection ref="adv" storage-key="system-listen" title="高级">
          <div data-focus="proxyListen">
            <a-form-item name="proxyListen" label="监听地址" extra="0.0.0.0 表示所有网卡，一般不用改" class="mb-0">
              <a-input v-model:value="draft.proxyListen" class="mono sy-narrow-field" />
              <a-alert
                v-if="isLoopbackListen(draft.proxyListen)"
                class="mt-2"
                type="warning"
                show-icon
                title="这是本机专用地址：只有服务器自己能连，其他设备都连不上。一般填 0.0.0.0。"
              />
            </a-form-item>
          </div>
        </AdvancedSection>
      </SectionCard>

      <SectionCard title="下载加速" description="服务器连不上 GitHub 时，规则集和中转机安装包会下载失败">
        <div data-focus="githubMirror">
          <a-form-item name="githubMirror" label="GitHub 下载加速前缀" extra="留空 = 直连 GitHub" class="mb-0">
            <div class="flex flex-wrap gap-2">
              <a-input v-model:value="draft.githubMirror" class="mono flex-1 min-w-[220px]" :placeholder="`例如 ${RECOMMENDED_MIRROR}`" allow-clear />
              <a-button :disabled="draft.githubMirror === RECOMMENDED_MIRROR" @click="draft.githubMirror = RECOMMENDED_MIRROR">
                使用推荐镜像
              </a-button>
            </div>
          </a-form-item>
        </div>
      </SectionCard>
    </a-form>

    <SectionCard v-if="loaded" title="界面">
      <div data-focus="advanced" class="sy-pref">
        <div class="min-w-0">
          <div class="font-500">
            显示高级功能
          </div>
          <div class="text-caption sy-faint">
            分流规则的 JSON 编辑、节点专属规则、规则继承等
          </div>
        </div>
        <a-switch :checked="prefs.advanced" aria-label="显示高级功能" @change="(v: unknown) => prefs.setAdvanced(!!v)" />
      </div>
    </SectionCard>

    <UnsavedBar :count="count" :saving="saving" @undo="reset" @save="save" />
  </div>
</template>

<style scoped>
.sy-narrow-field {
  max-width: 360px;
}
.sy-pref {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 16px;
}
.sy-faint {
  color: var(--sy-faint);
}
</style>
