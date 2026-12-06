<script setup lang="ts">
import type { Component } from 'vue'
import type { ConnList } from '@/api/types'
import { ApiOutlined, ArrowDownOutlined, ArrowUpOutlined, LaptopOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { bytesText, networkText, rateText, topView } from '@/utils/connections'
import { tileRate } from '@/utils/probeDashboard'

/**
 * v0.32 the summary row of the 连接 page, in the 我的服务器 tile style: 总下载速度, 总上传速度,
 * 连接数, 最占带宽的设备 — over every live connection (not the filtered ones; the server counts them
 * all, also past the rows it sent), so the sub lines say 「全部连接」. Totals, no status
 * colours. One layout per tile: label 20 + number 32 + one sub line 18 (100px); phones 2 × 2
 * small tiles (label + number).
 */
const props = defineProps<{ list: ConnList | null }>()

interface Tile {
  key: string
  label: string
  icon: Component
  value: string
  unit?: string
  /** the value is a name, not a number */
  text?: boolean
  sub: string
  tip: string
}

const tiles = computed<Tile[]>(() => {
  const l = props.list
  const ok = !!l?.available
  const none = ok ? '' : (l?.reason || '正在读取连接…')
  const t = l?.totals
  const rate = (key: string, label: string, icon: Component, bps: number, total: number, word: string, tip: string): Tile => {
    if (!ok || !t)
      return { key, label, icon, value: '—', sub: none, tip }
    const v = tileRate(bps)
    return { key, label, icon, value: v.value, unit: v.unit, sub: `全部连接共${word} ${bytesText(total)}`, tip }
  }
  const top = ok ? topView(l?.top) : null
  return [
    rate('down', '总下载速度', ArrowDownOutlined, t?.downRate ?? 0, t?.down ?? 0, '下载', '现在所有连接每秒下载的流量之和（两次读取之间的平均值），不管上面选了什么筛选；下面是这些连接到现在一共下载的'),
    rate('up', '总上传速度', ArrowUpOutlined, t?.upRate ?? 0, t?.up ?? 0, '上传', '现在所有连接每秒上传的流量之和（两次读取之间的平均值），不管上面选了什么筛选；下面是这些连接到现在一共上传的'),
    ok && t
      ? { key: 'count', label: '连接数', icon: ApiOutlined, value: String(t.count), sub: networkText(t.tcp ?? 0, t.udp ?? 0), tip: '经过这台机器、现在还开着的全部连接' }
      : { key: 'count', label: '连接数', icon: ApiOutlined, value: '—', sub: none, tip: '经过这台机器、现在还开着的连接' },
    top
      ? { key: 'top', label: '最占带宽的设备', icon: LaptopOutlined, value: top.name, text: true, sub: `↓ ${rateText(top.downRate)} · ↑ ${rateText(top.upRate)} · ${top.count} 个连接`, tip: `${top.name}：现在下载 ${rateText(top.downRate)}、上传 ${rateText(top.upRate)}，共 ${top.count} 个连接` }
      : { key: 'top', label: '最占带宽的设备', icon: LaptopOutlined, value: '—', sub: ok ? '现在没有设备在传输' : none, tip: '现在上传 + 下载速度最大的设备' },
  ]
})
</script>

<template>
  <div class="sy-cs-wrap">
    <div class="sy-cs" role="list" aria-label="连接总览">
      <a-tooltip v-for="t in tiles" :key="t.key" :title="t.tip" placement="bottom">
        <div class="sy-cs-tile" role="listitem" tabindex="0" :aria-label="`${t.label}：${t.value}${t.unit ?? ''}，${t.sub}`">
          <div class="sy-cs-head">
            <span class="sy-cs-label">{{ t.label }}</span>
            <component :is="t.icon" class="sy-cs-icon" aria-hidden="true" />
          </div>
          <div class="sy-cs-val">
            <span class="sy-cs-num" :class="t.text ? 'sy-cs-name' : 'sy-num'" :title="t.text ? t.value : undefined">{{ t.value }}</span>
            <span v-if="t.unit" class="sy-cs-unit">{{ t.unit }}</span>
          </div>
          <div class="sy-cs-sub sy-num" :title="t.sub">
            {{ t.sub }}
          </div>
        </div>
      </a-tooltip>
    </div>
  </div>
</template>

<style scoped>
.sy-cs-wrap {
  container-type: inline-size;
}
.sy-cs {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}
@container (min-width: 620px) {
  .sy-cs {
    grid-template-columns: repeat(4, minmax(0, 1fr));
    gap: 12px;
  }
}
/* three fixed rows: label 20, number 32, sub 18 (4 apart), padding 12 / 16 = 100px in every tile */
.sy-cs-tile {
  display: grid;
  grid-template-rows: 20px 32px 18px;
  row-gap: 4px;
  min-width: 0;
  padding: 12px 16px;
  background: var(--sy-surface);
  border: 1px solid var(--sy-line);
  border-radius: var(--sy-radius-lg);
  cursor: default;
}
.sy-cs-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
  font-size: 13px;
  line-height: 20px;
}
.sy-cs-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--sy-muted);
}
.sy-cs-icon {
  flex: none;
  font-size: 16px;
  color: var(--sy-faint);
}
.sy-cs-val {
  display: flex;
  align-items: baseline;
  flex-wrap: nowrap;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}
.sy-cs-num {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 26px;
  line-height: 32px;
  font-weight: 600;
  color: var(--sy-fg);
  letter-spacing: -.01em;
}
/* a device name: smaller than a number, still on the number's line */
.sy-cs-name {
  font-size: 20px;
  letter-spacing: 0;
}
.sy-cs-unit {
  flex: none;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-muted);
}
.sy-cs-sub {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
/* phones: 2 × 2 small tiles, label 18 + 4 + number 24, padding 8 (64px); the rest is in the tooltip */
@container (max-width: 619px) {
  .sy-cs-tile {
    grid-template-rows: 18px 24px;
    padding: 8px 10px;
  }
  .sy-cs-head {
    font-size: 12px;
    line-height: 18px;
  }
  .sy-cs-sub { display: none; }
  .sy-cs-icon { font-size: 14px; }
  .sy-cs-val { gap: 2px; }
  .sy-cs-num { font-size: 17px; line-height: 24px; }
  .sy-cs-name { font-size: 15px; }
  .sy-cs-unit {
    font-size: 11px;
    line-height: 16px;
  }
}
</style>
