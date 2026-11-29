<script setup lang="ts">
import { computed, nextTick, onMounted, reactive, ref, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { ApiError } from '@/api'
import StrengthMeter from '@/components/auth/StrengthMeter.vue'
import SectionCard from '@/components/ui/SectionCard.vue'
import { useAuthStore } from '@/stores/auth'
import { isWrongPassword } from '@/utils/authFlow'
import { feedback } from '@/utils/feedback'
import { USERNAME_ERROR, USERNAME_HINT, validUsername } from '@/utils/password'
import { flashField } from './settingsModel'

/** 系统设置 · 账号: change the admin username and/or password (POST /auth/account). */
const props = defineProps<{ focus?: string }>()
const emit = defineEmits<{ dirtyChange: [dirty: boolean] }>()

const auth = useAuthStore()
const router = useRouter()
const route = useRoute()
const model = reactive({ username: auth.username, old: '', next: '', confirm: '' })
const errors = reactive({ username: '', old: '', next: '', confirm: '', general: '' })
const busy = ref(false)
const rootRef = useTemplateRef<HTMLElement>('root')

watch(() => auth.username, (u) => {
  if (!dirty.value)
    model.username = u
})

const usernameChanged = computed(() => model.username.trim() !== auth.username)
const dirty = computed(() => usernameChanged.value || !!model.next || !!model.old)
watch(dirty, v => emit('dirtyChange', v), { immediate: true })

watch(() => model.username, () => (errors.username = ''))
watch(() => model.old, () => (errors.old = ''))
watch(() => model.next, () => (errors.next = ''))
watch(() => model.confirm, () => (errors.confirm = ''))

onMounted(async () => {
  await nextTick()
  if (props.focus)
    flashField(rootRef.value, props.focus)
})

function validate(): boolean {
  errors.general = ''
  errors.username = validUsername(model.username) ? '' : USERNAME_ERROR
  errors.old = model.old ? '' : '请输入当前密码'
  errors.next = model.next && model.next.length < 8 ? '至少 8 位' : ''
  errors.confirm = model.next && model.confirm !== model.next ? '两次输入的密码不一样' : ''
  if (!errors.username && !usernameChanged.value && !model.next)
    errors.general = '用户名和密码都没有修改'
  return !errors.username && !errors.old && !errors.next && !errors.confirm && !errors.general
}

async function submit() {
  if (busy.value || !validate())
    return
  busy.value = true
  try {
    await auth.changeAccount({
      old: model.old,
      username: usernameChanged.value ? model.username.trim() : undefined,
      new: model.next || undefined,
    })
    feedback.message.success('账号已更新')
    model.old = ''
    model.next = ''
    model.confirm = ''
    model.username = auth.username
  }
  catch (e) {
    if (e instanceof ApiError && isWrongPassword(e.status, e.code)) {
      errors.old = '当前密码不对'
    }
    else if (e instanceof ApiError && e.status === 401) {
      // the session is gone (server restarted / upgraded): send them to log in again
      auth.markLoggedOut()
      await router.replace({ name: 'login', query: { redirect: route.fullPath } })
    }
    else if (e instanceof ApiError && e.status === 429) {
      errors.general = `尝试次数太多，请 ${e.retryAfter ?? 60} 秒后再试`
    }
    else if (e instanceof ApiError && e.status === 400) {
      const msg = e.problems[0] ?? e.message
      if (msg.includes('用户名'))
        errors.username = msg
      else if (msg.includes('密码'))
        errors.next = msg
      else
        errors.general = msg
    }
    else {
      errors.general = e instanceof ApiError ? (e.status === 0 ? '连不上服务器，请确认 Switchyard 正在运行' : e.message) : '保存失败，请重试'
    }
  }
  finally {
    busy.value = false
  }
}

function reset() {
  Object.assign(model, { username: auth.username, old: '', next: '', confirm: '' })
  Object.assign(errors, { username: '', old: '', next: '', confirm: '', general: '' })
}
defineExpose({ dirty, reset })
</script>

<template>
  <div ref="root">
    <SectionCard title="账号" description="管理员登录 Switchyard 用的用户名和密码">
      <form class="sy-acct" novalidate @submit.prevent="submit">
        <div class="sy-field" data-focus="username">
          <label for="sy-acct-user" class="sy-label">用户名</label>
          <a-input id="sy-acct-user" v-model:value="model.username" autocomplete="username" autocapitalize="off" spellcheck="false" :status="errors.username ? 'error' : undefined" />
          <div class="text-caption" :class="errors.username ? 'sy-err' : 'sy-hint'">
            {{ errors.username || USERNAME_HINT }}
          </div>
        </div>
        <div class="sy-field" data-focus="password">
          <label for="sy-acct-old" class="sy-label">当前密码</label>
          <a-input-password id="sy-acct-old" v-model:value="model.old" autocomplete="current-password" :status="errors.old ? 'error' : undefined" />
          <div v-if="errors.old" class="text-caption sy-err">
            {{ errors.old }}
          </div>
        </div>
        <div class="sy-field">
          <label for="sy-acct-new" class="sy-label">新密码（不改就留空）</label>
          <a-input-password id="sy-acct-new" v-model:value="model.next" autocomplete="new-password" :status="errors.next ? 'error' : undefined" />
          <StrengthMeter v-if="model.next" :password="model.next" />
          <div v-if="errors.next" class="text-caption sy-err">
            {{ errors.next }}
          </div>
        </div>
        <div v-if="model.next" class="sy-field">
          <label for="sy-acct-confirm" class="sy-label">确认新密码</label>
          <a-input-password id="sy-acct-confirm" v-model:value="model.confirm" autocomplete="new-password" :status="errors.confirm ? 'error' : undefined" />
          <div v-if="errors.confirm" class="text-caption sy-err">
            {{ errors.confirm }}
          </div>
        </div>
        <a-alert v-if="errors.general" type="error" show-icon :title="errors.general" />
        <div class="sy-acct-foot">
          <a-button type="primary" html-type="submit" :loading="busy">
            保存
          </a-button>
          <span class="text-caption sy-hint">修改后，其他已登录的浏览器需要重新登录</span>
        </div>
      </form>
    </SectionCard>
  </div>
</template>

<style scoped>
.sy-acct {
  display: flex;
  flex-direction: column;
  gap: 16px;
  max-width: 420px;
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
.sy-acct-foot {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px 12px;
}
</style>
