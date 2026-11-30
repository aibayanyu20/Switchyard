<script setup lang="ts">
import type { ExportErrors } from '@/utils/backup'
import { reactive, ref, watch } from 'vue'
import { ApiError, backupApi } from '@/api'
import StrengthMeter from '@/components/auth/StrengthMeter.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { backupError, BACKUP_MIN_PASSWORD, fallbackBackupName, filenameFromDisposition, hasErrors, validateExport } from '@/utils/backup'
import { feedback } from '@/utils/feedback'

/** 备份与迁移 · 导出备份: POST /system/backup/export → an encrypted .sybak download. */
const model = reactive({ adminPassword: '', password: '', confirm: '' })
const errors = reactive<ExportErrors>({ adminPassword: '', password: '', confirm: '' })
const general = ref('')
const busy = ref(false)
const lastFile = ref('')

watch(() => model.adminPassword, () => (errors.adminPassword = ''))
watch(() => model.password, () => (errors.password = ''))
watch(() => model.confirm, () => (errors.confirm = ''))

function save(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = name
  a.rel = 'noopener'
  document.body.appendChild(a)
  a.click()
  a.remove()
  // give the browser time to start the download before the URL goes away
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

async function submit() {
  general.value = ''
  if (busy.value)
    return
  Object.assign(errors, validateExport(model))
  if (hasErrors(errors))
    return
  busy.value = true
  try {
    const { blob, disposition } = await backupApi.export(model.adminPassword, model.password)
    const name = filenameFromDisposition(disposition) || fallbackBackupName(new Date())
    save(blob, name)
    lastFile.value = name
    Object.assign(model, { adminPassword: '', password: '', confirm: '' })
    Object.assign(errors, { adminPassword: '', password: '', confirm: '' })
    feedback.message.success('备份已下载')
  }
  catch (e) {
    if (!(e instanceof ApiError)) {
      general.value = '导出失败，请重试'
      return
    }
    const { field, text } = backupError(e)
    if (field === 'adminPassword' || field === 'password')
      errors[field] = text
    else
      general.value = text
  }
  finally {
    busy.value = false
  }
}
</script>

<template>
  <SectionCard title="导出备份" description="把这台 Switchyard 的全部数据存成一个加密文件，用来搬家到另一台机器，或者留作备份">
    <form class="sy-bk" novalidate @submit.prevent="submit">
      <ul class="text-body-sm sy-bk-list">
        <li>包含：全部服务器、节点、设备、规则、订阅用户和设置，以及 SSH 凭据和节点密钥。</li>
        <li>正因为包含这些凭据，备份文件会用你设置的「备份密码」加密，恢复时要输入同一个密码。</li>
        <li>不包含运行缓存（sing-box 工作目录、下载的程序包），恢复后会自动重新生成。</li>
      </ul>

      <div class="sy-field">
        <label for="sy-bk-admin" class="sy-label">当前管理员密码</label>
        <a-input-password id="sy-bk-admin" v-model:value="model.adminPassword" autocomplete="current-password" :status="errors.adminPassword ? 'error' : undefined" />
        <div class="text-caption" :class="errors.adminPassword ? 'sy-err' : 'sy-hint'">
          {{ errors.adminPassword || '确认是你本人在操作' }}
        </div>
      </div>

      <div class="sy-field">
        <label for="sy-bk-pw" class="sy-label">备份密码</label>
        <a-input-password id="sy-bk-pw" v-model:value="model.password" autocomplete="new-password" :status="errors.password ? 'error' : undefined" />
        <StrengthMeter v-if="model.password" :password="model.password" />
        <div class="text-caption" :class="errors.password ? 'sy-err' : 'sy-hint'">
          {{ errors.password || `至少 ${BACKUP_MIN_PASSWORD} 位。忘了这个密码，备份就打不开了，请记下来` }}
        </div>
      </div>

      <div class="sy-field">
        <label for="sy-bk-pw2" class="sy-label">确认备份密码</label>
        <a-input-password id="sy-bk-pw2" v-model:value="model.confirm" autocomplete="new-password" :status="errors.confirm ? 'error' : undefined" />
        <div v-if="errors.confirm" class="text-caption sy-err">
          {{ errors.confirm }}
        </div>
      </div>

      <a-alert v-if="general" type="error" show-icon :title="general" />

      <div class="sy-bk-foot">
        <a-button type="primary" html-type="submit" :loading="busy">
          下载备份
        </a-button>
        <span v-if="lastFile" class="text-caption sy-hint">已下载 {{ lastFile }}，请放在安全的地方</span>
      </div>
    </form>
  </SectionCard>
</template>

<style scoped>
.sy-bk {
  display: flex;
  flex-direction: column;
  gap: 16px;
  max-width: 480px;
}
.sy-bk-list {
  margin: 0;
  padding-left: 18px;
  display: flex;
  flex-direction: column;
  gap: 4px;
  color: var(--sy-muted);
}
.sy-field {
  display: flex;
  flex-direction: column;
  gap: 6px;
}
.sy-label {
  font-weight: 500;
  color: var(--sy-fg);
}
.sy-hint {
  color: var(--sy-faint);
}
.sy-err {
  color: var(--sy-bad);
}
.sy-bk-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
  overflow-wrap: anywhere;
}
</style>
