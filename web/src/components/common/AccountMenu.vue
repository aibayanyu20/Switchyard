<script setup lang="ts">
import { DownOutlined, KeyOutlined, LogoutOutlined } from '@antdv-next/icons'
import { computed, ref } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { useStatusStore } from '@/stores/status'
import { confirm } from '@/utils/feedback'
import ThemeToggle from './ThemeToggle.vue'

/** Avatar + username; popover: 修改账号密码 · 外观 · 版本 · 退出登录. `compact` = avatar only. */
withDefaults(defineProps<{ compact?: boolean, placement?: 'topLeft' | 'bottomRight' | 'rightBottom' }>(), { compact: false, placement: 'topLeft' })

const auth = useAuthStore()
const statusStore = useStatusStore()
const router = useRouter()
const open = ref(false)

const name = computed(() => auth.username)
const initial = computed(() => name.value.slice(0, 1).toUpperCase())
const version = computed(() => statusStore.status?.version ?? '')

function goAccount() {
  open.value = false
  void router.push({ name: 'system', query: { tab: 'account' } })
}

async function logout() {
  open.value = false
  if (!(await confirm({ title: '退出登录？', okText: '退出' })))
    return
  try {
    await auth.logout()
  }
  finally {
    await router.push({ name: 'login' })
  }
}
</script>

<template>
  <a-popover v-model:open="open" trigger="click" :placement="placement" :arrow="false">
    <template #content>
      <div class="sy-am">
        <div class="sy-am-who">
          <span class="sy-am-avatar sy-am-avatar--lg" aria-hidden="true">{{ initial }}</span>
          <div class="min-w-0">
            <div class="sy-am-name">
              {{ name }}
            </div>
            <div class="text-caption sy-am-sub">
              管理员
            </div>
          </div>
        </div>
        <button type="button" class="sy-am-item" @click="goAccount">
          <KeyOutlined aria-hidden="true" />
          修改账号密码
        </button>
        <div class="sy-am-row">
          <span class="text-body-sm">外观</span>
          <ThemeToggle compact />
        </div>
        <div v-if="version" class="sy-am-ver text-caption">
          版本 {{ version.startsWith('v') ? version : `v${version}` }}
        </div>
        <button type="button" class="sy-am-item sy-am-item--danger" @click="logout">
          <LogoutOutlined aria-hidden="true" />
          退出登录
        </button>
      </div>
    </template>
    <button type="button" class="sy-am-trigger" :class="{ 'sy-am-trigger--compact': compact }" :aria-label="`账号：${name}`">
      <span class="sy-am-avatar" aria-hidden="true">{{ initial }}</span>
      <template v-if="!compact">
        <span class="sy-am-tname">{{ name }}</span>
        <DownOutlined class="sy-am-caret" aria-hidden="true" />
      </template>
    </button>
  </a-popover>
</template>

<style scoped>
.sy-am-trigger {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-width: 0;
  padding: 6px 8px;
  border: 0;
  border-radius: var(--sy-radius-md);
  background: none;
  color: var(--sy-fg);
  font: inherit;
  cursor: pointer;
  transition: background-color .15s ease-out;
}
.sy-am-trigger:hover {
  background: var(--sy-sunken);
}
.sy-am-trigger--compact {
  width: auto;
  padding: 4px;
}
.sy-am-avatar {
  flex: none;
  display: grid;
  place-items: center;
  width: 28px;
  height: 28px;
  border-radius: 999px;
  background: var(--sy-accent-soft);
  color: var(--sy-accent);
  font-size: 13px;
  font-weight: 600;
}
.sy-am-avatar--lg {
  width: 36px;
  height: 36px;
  font-size: 15px;
}
.sy-am-tname {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  text-align: start;
  font-size: 13px;
  font-weight: 500;
}
.sy-am-caret {
  font-size: 10px;
  color: var(--sy-faint);
}
.sy-am {
  display: flex;
  flex-direction: column;
  gap: 4px;
  width: 240px;
}
.sy-am-who {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 4px 4px 10px;
  margin-bottom: 4px;
  border-bottom: 1px solid var(--sy-line);
}
.sy-am-name {
  font-weight: 600;
  overflow: hidden;
  text-overflow: ellipsis;
}
.sy-am-sub, .sy-am-ver {
  color: var(--sy-faint);
}
.sy-am-ver {
  padding: 4px 8px;
}
.sy-am-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 8px;
  border: 0;
  border-radius: var(--sy-radius-sm);
  background: none;
  color: var(--sy-fg);
  font: inherit;
  font-size: 14px;
  text-align: start;
  cursor: pointer;
}
.sy-am-item:hover {
  background: var(--sy-sunken);
}
.sy-am-item--danger {
  color: var(--sy-bad);
}
.sy-am-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 8px;
  color: var(--sy-muted);
}
</style>
