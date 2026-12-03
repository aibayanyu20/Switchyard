<script setup lang="ts">
import type { NatMapping } from '@/utils/natPorts'
import { computed } from 'vue'
import { natUdpText } from '@/utils/natPorts'

/** The forwards to add at the provider of a NAT machine, with the ones that need UDP marked. */
const props = defineProps<{ rows: NatMapping[] }>()
const udp = computed(() => natUdpText(props.rows))
</script>

<template>
  <div class="grid gap-2 min-w-0">
    <div class="sy-nm" role="table" aria-label="要添加的端口映射">
      <div class="sy-nm-row sy-nm-head" role="row">
        <span role="columnheader">外网端口</span>
        <span role="columnheader">内网端口</span>
        <span role="columnheader">映射类型</span>
        <span role="columnheader">用途</span>
      </div>
      <div v-for="r in rows" :key="r.local" class="sy-nm-row" role="row">
        <span role="cell" class="mono">{{ r.public }}</span>
        <span role="cell" class="mono">{{ r.local }}</span>
        <span role="cell" class="flex flex-wrap gap-1">
          <span v-if="r.tcp" class="sy-chip">TCP</span>
          <span v-if="r.udp" class="sy-chip sy-chip-warn">UDP</span>
        </span>
        <span role="cell" class="min-w-0 sy-break text-body-sm">{{ r.names.join('、') }}</span>
      </div>
    </div>
    <div v-if="udp" class="text-body-sm text-sy-warn font-500">
      {{ udp }}
    </div>
  </div>
</template>

<style scoped>
.sy-nm {
  display: grid;
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  overflow: hidden;
}
.sy-nm-row {
  display: grid;
  grid-template-columns: 68px 68px 92px minmax(0, 1fr);
  align-items: center;
  gap: 4px 8px;
  padding: 8px 12px;
  border-top: 1px solid var(--sy-line);
}
.sy-nm-row:first-child { border-top: 0; }
.sy-nm-head {
  background: var(--sy-sunken);
  font-size: 12px;
  color: var(--sy-muted);
}
@media (max-width: 400px) {
  .sy-nm-row { grid-template-columns: 56px 56px 52px minmax(0, 1fr); padding: 8px; }
}
</style>
