<script setup lang="ts">
import CodeBlock from '@/components/ui/CodeBlock.vue'

/**
 * Server-side commands for a lost setup link (mode setup) or a forgotten password (mode reset).
 */
withDefaults(defineProps<{ mode?: 'setup' | 'reset' }>(), { mode: 'setup' })
</script>

<template>
  <div class="sy-slh">
    <template v-if="mode === 'setup'">
      <p class="text-body-sm sy-slh-p">
        在服务器上运行这条命令，会重新显示设置链接（过期了会自动换一个新的）：
      </p>
      <CodeBlock inline code="sudo switchyard setup-link" what="命令" />
      <p class="text-caption sy-slh-p sy-slh-sub">
        Docker：
      </p>
      <CodeBlock inline code="docker compose exec switchyard switchyard setup-link" what="命令" />
    </template>
    <template v-else>
      <p class="text-body-sm sy-slh-p">
        在服务器上运行：sudo switchyard admin-password，按提示输入新密码。
      </p>
      <CodeBlock inline code="sudo switchyard admin-password" what="命令" />
      <p class="text-caption sy-slh-p sy-slh-sub">
        Docker：
      </p>
      <CodeBlock inline code="docker compose exec switchyard switchyard admin-password" what="命令" />
    </template>
  </div>
</template>

<style scoped>
.sy-slh {
  display: flex;
  flex-direction: column;
  gap: 8px;
  text-align: start;
}
.sy-slh-p {
  margin: 0;
  color: var(--sy-muted);
}
.sy-slh-sub {
  margin-top: 4px;
  color: var(--sy-faint);
}
</style>
