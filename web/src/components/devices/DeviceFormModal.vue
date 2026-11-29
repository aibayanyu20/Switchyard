<script setup lang="ts">
import type { FormInstance } from 'antdv-next'
import type { AccessMethod, Device, DeviceInput, OutboundRef } from '@/api/types'
import { computed, reactive, ref, shallowRef, watch } from 'vue'
import { devicesApi } from '@/api'
import OutboundSelect from '@/components/common/OutboundSelect.vue'
import IdentifierInput from '@/components/gateway/IdentifierInput.vue'
import { useAction } from '@/composables/useAsync'
import { identifierProblem } from '@/utils/gateway'

const props = defineProps<{
  /** device to edit; omit to create */
  device?: Device | null
}>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [device: Device] }>()

const isEdit = computed(() => !!props.device)
const formRef = shallowRef<FormInstance>()

interface FormModel {
  name: string
  note: string
  access: AccessMethod
  username: string
  password: string
  defaultOutbound: OutboundRef | undefined
  enabled: boolean
  sourceIps: string[]
  sourceMacs: string[]
}

const model = reactive<FormModel>({ name: '', note: '', access: 'socks5', username: '', password: '', defaultOutbound: 'direct', enabled: true, sourceIps: [], sourceMacs: [] })

watch(open, (v) => {
  if (!v)
    return
  const d = props.device
  Object.assign(model, d
    ? { name: d.name, note: d.note, access: d.access, username: d.username, password: d.password, defaultOutbound: d.defaultOutbound, enabled: d.enabled, sourceIps: [...(d.sourceIps ?? [])], sourceMacs: [...(d.sourceMacs ?? [])] }
    : { name: '', note: '', access: 'socks5', username: '', password: '', defaultOutbound: 'direct', enabled: true, sourceIps: [], sourceMacs: [] })
  formRef.value?.clearValidate?.()
}, { immediate: true })

const rules = {
  name: [{ required: true, message: '请输入名称' }, { max: 64, message: '最多 64 个字符' }],
  username: [{ pattern: /^[a-z0-9][a-z0-9_-]{1,31}$/, message: '小写字母/数字开头，2–32 位，可含 _ -' }],
  password: [{ pattern: /^[\x21-\x39\x3B-\x3F\x41-\x7E]{4,64}$/, message: '4–64 位可见 ASCII，不能含 : @ 和空格' }],
  defaultOutbound: [{ required: true, message: '请选择默认出口' }],
}

const isGateway = computed(() => model.access === 'gateway')
const idProblem = computed(() => identifierProblem(model.access, model.sourceIps, model.sourceMacs))
/** identifiers section open: always for 旁路由, on demand for proxy devices */
const showIds = computed(() => isGateway.value || model.sourceIps.length + model.sourceMacs.length > 0 || idsOpen.value)
const idsOpen = ref(false)
watch(open, (v) => {
  if (v)
    idsOpen.value = false
})

const { pending, exec } = useAction(async () => {
  const input: DeviceInput = {
    name: model.name.trim(),
    note: model.note,
    access: model.access,
    username: model.username.trim(),
    password: model.password,
    defaultOutbound: model.defaultOutbound ?? 'direct',
    enabled: model.enabled,
    sourceIps: [...model.sourceIps],
    sourceMacs: [...model.sourceMacs],
  }
  const res = props.device
    ? await devicesApi.update(props.device.id, {
      ...input,
      inheritNodeRules: props.device.inheritNodeRules !== false,
      inheritGlobalRules: props.device.inheritGlobalRules !== false,
    })
    : await devicesApi.create({ ...input, rules: [] })
  emit('saved', res.device)
  open.value = false
})

async function submit() {
  if (idProblem.value)
    return
  try {
    await formRef.value?.validate()
  }
  catch {
    return
  }
  await exec()
}
</script>

<template>
  <a-modal
    v-model:open="open"
    :title="isEdit ? '编辑设备' : '添加设备'"
    :confirm-loading="pending"
    :ok-text="isEdit ? '保存' : '添加'"
    :ok-button-props="{ disabled: !!idProblem }"
    destroy-on-hidden
    @ok="submit"
  >
    <a-form ref="formRef" layout="vertical" :model="model" :rules="rules" class="mt-4">
      <a-form-item name="name" label="名称">
        <a-input v-model:value="model.name" placeholder="例如：开发机 dev-01" :maxlength="64" />
      </a-form-item>
      <a-form-item name="note" label="备注">
        <a-input v-model:value="model.note" placeholder="可选" />
      </a-form-item>
      <a-form-item name="access" label="接入方式" :extra="isGateway ? '旁路由：设备把网关和 DNS 指向本服务器即可，不需要账号密码。' : 'SOCKS5 与 HTTP 共用同一个端口，这里只决定默认展示哪种连接串。'">
        <a-radio-group v-model:value="model.access" option-type="button">
          <a-radio-button value="gateway">
            旁路由
          </a-radio-button>
          <a-radio-button value="socks5">
            SOCKS5
          </a-radio-button>
          <a-radio-button value="http">
            HTTP
          </a-radio-button>
        </a-radio-group>
      </a-form-item>
      <div v-if="showIds" class="mb-4">
        <div v-if="!isGateway" class="text-[12.5px] color-ant-text-tertiary mb-2">
          旁路由识别（可选）：这些地址经旁路由过来的流量也按这台设备的规则走。
        </div>
        <IdentifierInput :ips="model.sourceIps" :macs="model.sourceMacs" :required="isGateway" @change="v => { model.sourceIps = v.ips; model.sourceMacs = v.macs }" />
      </div>
      <a-button v-else type="link" size="small" class="px-0! mb-3" @click="idsOpen = true">
        + 同时按 IP / MAC 识别这台设备的旁路由流量
      </a-button>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-x-4">
        <a-form-item name="username" :label="isGateway ? '标识名' : '用户名'" :extra="isGateway ? '内部标识，旁路由设备用不到' : isEdit ? undefined : '留空则根据名称自动生成'">
          <a-input v-model:value="model.username" class="mono" placeholder="自动生成" autocomplete="off" />
        </a-form-item>
        <a-form-item v-if="!isGateway" name="password" label="密码" :extra="isEdit ? undefined : '留空则自动生成 16 位'">
          <a-input v-model:value="model.password" class="mono" placeholder="自动生成" autocomplete="off" />
        </a-form-item>
      </div>
      <a-form-item name="defaultOutbound" label="默认出口" extra="没有规则命中时使用">
        <OutboundSelect v-model:value="model.defaultOutbound" />
      </a-form-item>
      <a-form-item name="enabled" label="启用">
        <a-switch v-model:checked="model.enabled" />
      </a-form-item>
    </a-form>
  </a-modal>
</template>
