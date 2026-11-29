<script setup lang="ts">
import type { AccessMethod, Device } from '@/api/types'
import { computed, reactive, ref, watch } from 'vue'
import { devicesApi } from '@/api'
import IdentifierInput from '@/components/gateway/IdentifierInput.vue'
import AdvancedSection from '@/components/ui/AdvancedSection.vue'
import ResponsiveDialog from '@/components/ui/ResponsiveDialog.vue'
import { useLeaveGuard } from '@/composables/useLeaveGuard'
import { deviceInput } from '@/utils/device'
import { identifierProblem } from '@/utils/gateway'

/**
 * 编辑设备: 名称, 备注, 启用; 旁路由 devices also their IP / MAC. 高级: 用户名 / 密码 and the
 * access method. Exit and rules live on the device page (上网方式), not here.
 */
const props = defineProps<{ device: Device | null }>()
const open = defineModel<boolean>('open', { required: true })
const emit = defineEmits<{ saved: [device: Device] }>()

interface Form {
  name: string
  note: string
  enabled: boolean
  access: AccessMethod
  username: string
  password: string
  sourceIps: string[]
  sourceMacs: string[]
}
const form = reactive<Form>({ name: '', note: '', enabled: true, access: 'socks5', username: '', password: '', sourceIps: [], sourceMacs: [] })
const initial = ref('')
const snapshot = () => JSON.stringify(form)

watch(open, (v) => {
  const d = props.device
  if (!v || !d)
    return
  Object.assign(form, {
    name: d.name,
    note: d.note,
    enabled: d.enabled,
    access: d.access,
    username: d.username,
    password: d.password,
    sourceIps: [...(d.sourceIps ?? [])],
    sourceMacs: [...(d.sourceMacs ?? [])],
  })
  initial.value = snapshot()
  touched.value = false
}, { immediate: true })

const touched = ref(false)
const isGateway = computed(() => form.access === 'gateway')
const problems = computed(() => {
  const p: Partial<Record<'name' | 'username' | 'password' | 'ids', string>> = {}
  const name = form.name.trim()
  if (!name)
    p.name = '请输入名称'
  else if (name.length > 64)
    p.name = '最多 64 个字符'
  if (form.username && !/^[a-z0-9][a-z0-9_-]{1,31}$/.test(form.username.trim()))
    p.username = '小写字母或数字开头，2–32 位，可含 _ -'
  if (!isGateway.value && form.password && !/^[\x21-\x39\x3B-\x3F\x41-\x7E]{4,64}$/.test(form.password))
    p.password = '4–64 位，不能含 : @ 和空格'
  const ids = identifierProblem(form.access, form.sourceIps, form.sourceMacs)
  if (ids)
    p.ids = ids
  return p
})
const hasProblem = computed(() => Object.keys(problems.value).length > 0)
const dirty = computed(() => open.value && snapshot() !== initial.value)
const { confirmDiscard } = useLeaveGuard(dirty, { route: false })

async function cancel() {
  if (await confirmDiscard())
    open.value = false
}

const saving = ref(false)
async function save() {
  touched.value = true
  const d = props.device
  if (!d || hasProblem.value)
    return
  saving.value = true
  try {
    const res = await devicesApi.update(d.id, deviceInput(d, {
      name: form.name.trim(),
      note: form.note.trim(),
      enabled: form.enabled,
      access: form.access,
      username: form.username.trim(),
      password: form.password,
      sourceIps: [...form.sourceIps],
      sourceMacs: [...form.sourceMacs],
    }))
    emit('saved', res.device)
    initial.value = snapshot()
    open.value = false
  }
  catch {}
  finally {
    saving.value = false
  }
}
</script>

<template>
  <ResponsiveDialog v-model:open="open" title="编辑设备" :width="560" :before-close="confirmDiscard">
    <form class="sy-de" @submit.prevent="save">
      <div class="sy-de-field">
        <label for="sy-de-name" class="sy-de-label">名称</label>
        <a-input id="sy-de-name" v-model:value="form.name" :maxlength="64" :status="touched && problems.name ? 'error' : undefined" />
        <div v-if="touched && problems.name" class="text-caption sy-de-err">
          {{ problems.name }}
        </div>
      </div>
      <div class="sy-de-field">
        <label for="sy-de-note" class="sy-de-label">备注</label>
        <a-input id="sy-de-note" v-model:value="form.note" placeholder="可选" />
      </div>
      <div v-if="isGateway || form.sourceIps.length || form.sourceMacs.length" class="sy-de-field">
        <div class="sy-de-label">
          设备的 IP / MAC
        </div>
        <IdentifierInput :ips="form.sourceIps" :macs="form.sourceMacs" :required="isGateway" @change="v => { form.sourceIps = v.ips; form.sourceMacs = v.macs }" />
        <div v-if="touched && problems.ids" class="text-caption sy-de-err">
          {{ problems.ids }}
        </div>
      </div>
      <div class="sy-de-switch">
        <a-switch v-model:checked="form.enabled" aria-label="启用" />
        <span>启用这台设备</span>
      </div>

      <AdvancedSection storage-key="edit-device" title="高级">
        <div class="sy-stack">
          <div class="sy-de-field">
            <div class="sy-de-label">
              接入方式
            </div>
            <a-radio-group v-model:value="form.access" option-type="button">
              <a-radio-button value="gateway">
                旁路由
              </a-radio-button>
              <a-radio-button value="socks5">
                代理账号
              </a-radio-button>
              <a-radio-button value="http">
                代理账号（优先显示 HTTP）
              </a-radio-button>
            </a-radio-group>
          </div>
          <div class="sy-de-grid">
            <div class="sy-de-field">
              <label for="sy-de-user" class="sy-de-label">{{ isGateway ? '标识名' : '用户名' }}</label>
              <a-input id="sy-de-user" v-model:value="form.username" class="mono" autocomplete="off" :status="problems.username ? 'error' : undefined" />
              <div v-if="problems.username" class="text-caption sy-de-err">
                {{ problems.username }}
              </div>
            </div>
            <div v-if="!isGateway" class="sy-de-field">
              <label for="sy-de-pass" class="sy-de-label">密码</label>
              <a-input id="sy-de-pass" v-model:value="form.password" class="mono" autocomplete="off" :status="problems.password ? 'error' : undefined" />
              <div v-if="problems.password" class="text-caption sy-de-err">
                {{ problems.password }}
              </div>
            </div>
          </div>
          <div class="text-caption sy-de-hint">
            改了用户名或密码，设备上的代理设置也要跟着改。
          </div>
        </div>
      </AdvancedSection>
      <button type="submit" hidden />
    </form>
    <template #footer>
      <a-button @click="cancel">
        取消
      </a-button>
      <a-button type="primary" :loading="saving" @click="save">
        保存
      </a-button>
    </template>
  </ResponsiveDialog>
</template>

<style scoped>
.sy-de {
  display: flex;
  flex-direction: column;
  gap: 16px;
}
.sy-de-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}
.sy-de-label {
  font-weight: 600;
}
.sy-de-err {
  color: var(--sy-bad);
}
.sy-de-hint {
  color: var(--sy-faint);
}
.sy-de-switch {
  display: flex;
  align-items: center;
  gap: 10px;
}
.sy-de-grid {
  display: grid;
  gap: 16px;
  grid-template-columns: repeat(auto-fit, minmax(min(100%, 200px), 1fr));
}
</style>
