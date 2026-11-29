<script setup lang="ts">
import { KeyOutlined, LogoutOutlined, RightOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'
import { confirm } from '@/utils/feedback'
import { useNav } from './nav'
import ThemeToggle from './ThemeToggle.vue'

/** Phone 更多 sheet: 订阅 / 用量 / 分流规则 / 线路图 / 系统设置, 外观, 修改账号密码, 退出登录. */
const open = defineModel<boolean>('open', { required: true })
const { items, active } = useNav()
const rest = computed(() => items.value.filter(i => i.group !== 'main' || i.tab === false))
const router = useRouter()
const auth = useAuthStore()

function go(name: string, query?: Record<string, string>) {
  open.value = false
  void router.push({ name, query })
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
  <a-drawer v-model:open="open" placement="bottom" size="auto" title="更多" root-class="sy-sheet">
    <ul class="sy-ms-list">
      <li v-for="i in rest" :key="i.name">
        <button type="button" class="sy-ms-item" :class="{ 'sy-ms-item--on': active === i.name }" @click="go(i.name)">
          <component :is="i.icon" class="sy-ms-icon" />
          <span class="flex-1">{{ i.label }}</span>
          <span v-if="i.count" class="sy-ms-count" :class="{ 'sy-ms-count--warn': i.countTone === 'warn' }">{{ i.count }}</span>
          <RightOutlined class="sy-ms-chev" />
        </button>
      </li>
    </ul>
    <div class="sy-ms-sep" />
    <div class="sy-ms-row">
      <span>外观</span>
      <ThemeToggle />
    </div>
    <button type="button" class="sy-ms-item" @click="go('system', { tab: 'account' })">
      <KeyOutlined class="sy-ms-icon" />
      <span class="flex-1">修改账号密码</span>
      <RightOutlined class="sy-ms-chev" />
    </button>
    <button type="button" class="sy-ms-item sy-ms-item--danger" @click="logout">
      <LogoutOutlined class="sy-ms-icon" />
      <span class="flex-1">退出登录</span>
    </button>
  </a-drawer>
</template>

<style scoped>
.sy-ms-list {
  margin: 0;
  padding: 0;
  list-style: none;
}
.sy-ms-item {
  display: flex;
  align-items: center;
  gap: 12px;
  width: 100%;
  min-height: 48px;
  padding: 0 8px;
  border: 0;
  border-radius: var(--sy-radius-md);
  background: none;
  color: var(--sy-fg);
  font: inherit;
  font-size: 15px;
  text-align: start;
  cursor: pointer;
}
.sy-ms-item:active {
  background: var(--sy-sunken);
}
.sy-ms-item--on {
  color: var(--sy-accent);
}
.sy-ms-item--danger {
  color: var(--sy-bad);
}
.sy-ms-icon {
  font-size: 18px;
}
.sy-ms-chev {
  font-size: 12px;
  color: var(--sy-faint);
}
.sy-ms-count {
  padding: 0 8px;
  border-radius: 999px;
  background: var(--sy-sunken);
  color: var(--sy-muted);
  font-size: 12px;
  line-height: 20px;
}
.sy-ms-count--warn {
  background: var(--sy-warn-soft);
  color: var(--sy-warn);
}
.sy-ms-sep {
  height: 1px;
  margin: 8px 0;
  background: var(--sy-line);
}
.sy-ms-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 48px;
  padding: 0 8px;
  color: var(--sy-fg);
  font-size: 15px;
}
</style>
