<script setup lang="ts">
import type { Component } from 'vue'
import type { ServerRowModel } from '@/utils/probeDashboard'
import { ArrowDownOutlined, ArrowUpOutlined, DatabaseOutlined, HddOutlined, SwapOutlined, WalletOutlined } from '@antdv-next/icons'
import { computed } from 'vue'
import { shortBytes, summarize, tileBytes, tileRate } from '@/utils/probeDashboard'
import { CURRENCY_SYMBOL, formatMoney, formatMoneyShort, remainingSummary, remainingTipLines } from '@/utils/serverPrice'

/**
 * v0.31 the summary row of 我的服务器: 内存, 硬盘, 剩余价值, 本期流量, 实时上行, 实时下行 over all
 * servers (not the filtered ones). Totals, not states: no status colours here.
 * One fixed layout for every tile: label 20 + 4 + number 32 + 4 + one sub line 18, padded
 * 12 / 16 (100px). Nothing wraps: the number line is the number and its unit only (the total
 * 「共 268.0 GB」 is on the sub line), the sub line is cut with 「…」 (all of it in the title
 * and the tooltip). On a phone the tiles are 3 × 2 small ones (label + number, 64px) so the
 * first card is on screen.
 */
const props = defineProps<{ rows: ServerRowModel[] }>()

interface Tile {
  key: string
  label: string
  icon: Component
  value: string
  unit?: string
  /** the one line under the number (「共 268.0 GB · 8 台在线」) */
  sub: string
  tip: string[]
}

const tiles = computed<Tile[]>(() => {
  const t = summarize(props.rows)
  const onlineSub = t.online ? `${t.online} 台在线` : '没有在线的服务器'
  const none = !t.online

  const bytesTile = (key: string, label: string, icon: Component, used: number, total: number, tip: string): Tile => {
    if (none)
      return { key, label, icon, value: '—', sub: onlineSub, tip: [tip] }
    const v = tileBytes(used)
    return { key, label, icon, value: v.value, unit: v.unit, sub: `共 ${shortBytes(total)} · ${onlineSub}`, tip: [`${tip}：${shortBytes(used)} / ${shortBytes(total)}`] }
  }
  const rateTile = (key: string, label: string, icon: Component, bps: number, tip: string): Tile => {
    if (none)
      return { key, label, icon, value: '—', sub: onlineSub, tip: [tip] }
    const v = tileRate(bps)
    return { key, label, icon, value: v.value, unit: v.unit, sub: onlineSub, tip: [tip] }
  }

  // 剩余价值: per currency, no exchange rates; a currency worth nothing (only expired servers) is
  // left out of the tile (it is in the tooltip)
  const rs = remainingSummary(props.rows.map(r => r.server.info))
  const worth = rs.totals.filter(x => x.amount >= 0.005)
  const main = worth[0] ?? rs.totals[0]
  const money: Tile = main
    ? {
        key: 'value',
        label: '剩余价值',
        icon: WalletOutlined,
        value: formatMoney(main.currency, main.amount).slice(CURRENCY_SYMBOL[main.currency].length),
        unit: CURRENCY_SYMBOL[main.currency],
        sub: worth.length > 1 ? worth.slice(1).map(x => `+ ${formatMoneyShort(x.currency, x.amount)}`).join(' ') : `${rs.counted} 台计入`,
        tip: remainingTipLines(rs),
      }
    : { key: 'value', label: '剩余价值', icon: WalletOutlined, value: '—', sub: '在服务器详情的「购买与到期」里填价格和到期日', tip: remainingTipLines(rs) }

  const period = t.period === null ? null : tileBytes(t.period)
  const traffic: Tile = {
    key: 'period',
    label: '本期流量',
    icon: SwapOutlined,
    value: period ? period.value : '—',
    unit: period?.unit,
    // 开机以来 is said in the tooltip (the line stays one line in a narrow tile)
    sub: t.dataCount ? `↑${shortBytes(t.txTotal)} ↓${shortBytes(t.rxTotal)}` : (period ? `${t.periodCount} 台出口` : '没有开启用量统计的出口'),
    tip: ['出口服务器本计费周期已用流量之和（按各自的计费方式）；中转机和关了用量统计的不算', ...(t.dataCount ? [`下面一行是开机以来所有网卡的上传 / 下载总量（↑${shortBytes(t.txTotal)} ↓${shortBytes(t.rxTotal)}），服务器重启后从 0 开始`] : [])],
  }

  return [
    bytesTile('mem', '内存', DatabaseOutlined, t.memUsed, t.memTotal, '在线服务器的内存用量之和（已用 = 总量 − 可用）'),
    bytesTile('disk', '硬盘', HddOutlined, t.diskUsed, t.diskTotal, '在线服务器根分区 / 的用量之和'),
    money,
    traffic,
    rateTile('up', '实时上行', ArrowUpOutlined, t.txRate, '在线服务器现在每秒发出的流量之和'),
    rateTile('down', '实时下行', ArrowDownOutlined, t.rxRate, '在线服务器现在每秒收到的流量之和'),
  ]
})
</script>

<template>
  <div class="sy-pt-wrap">
    <div class="sy-pt" role="list" aria-label="服务器总览">
      <a-tooltip v-for="t in tiles" :key="t.key" placement="bottom">
        <template #title>
          <div v-for="(line, i) in t.tip" :key="i">
            {{ line }}
          </div>
        </template>
        <div class="sy-pt-tile" role="listitem" tabindex="0">
          <div class="sy-pt-head">
            <span class="sy-pt-label">{{ t.label }}</span>
            <component :is="t.icon" class="sy-pt-icon" aria-hidden="true" />
          </div>
          <div class="sy-pt-val">
            <template v-if="t.key === 'value' && t.unit">
              <span class="sy-pt-cur">{{ t.unit }}</span><span class="sy-pt-num sy-num">{{ t.value }}</span>
            </template>
            <template v-else>
              <span class="sy-pt-num sy-num">{{ t.value }}</span>
              <span v-if="t.unit" class="sy-pt-unit">{{ t.unit }}</span>
            </template>
          </div>
          <div class="sy-pt-sub sy-num" :title="t.sub">
            {{ t.sub }}
          </div>
        </div>
      </a-tooltip>
    </div>
  </div>
</template>

<style scoped>
.sy-pt-wrap {
  container-type: inline-size;
}
.sy-pt {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}
@container (min-width: 620px) {
  .sy-pt { gap: 12px; }
}
@container (min-width: 1100px) {
  .sy-pt { grid-template-columns: repeat(6, minmax(0, 1fr)); }
}
/* three fixed rows: label 20, number 32, sub 18 (4 apart), padding 12 / 16 = 100px in every tile */
.sy-pt-tile {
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
.sy-pt-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
  font-size: 13px;
  line-height: 20px;
}
.sy-pt-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--sy-muted);
}
.sy-pt-icon {
  flex: none;
  font-size: 16px;
  color: var(--sy-faint);
}
/* the number and its unit, never wrapped */
.sy-pt-val {
  display: flex;
  align-items: baseline;
  flex-wrap: nowrap;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}
.sy-pt-num {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-size: 26px;
  line-height: 32px;
  font-weight: 600;
  color: var(--sy-fg);
  letter-spacing: -.01em;
}
/* the same 3px half-leading as the number: the 「¥」 shares its baseline without growing the line */
.sy-pt-cur {
  flex: none;
  font-size: 20px;
  line-height: 26px;
  font-weight: 600;
  color: var(--sy-fg);
  margin-inline-end: -2px;
}
.sy-pt-unit {
  flex: none;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-muted);
}
.sy-pt-sub {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: 12px;
  line-height: 18px;
  color: var(--sy-faint);
}
/* phones: 3 × 2 small tiles, label 18 + 4 + number 24, padding 8 (64px); the rest is in the tooltip */
@container (max-width: 619px) {
  .sy-pt-tile {
    grid-template-rows: 18px 24px;
    padding: 8px;
  }
  .sy-pt-head {
    font-size: 12px;
    line-height: 18px;
  }
  .sy-pt-icon,
  .sy-pt-sub { display: none; }
  .sy-pt-val { gap: 2px; }
  .sy-pt-num { font-size: 17px; line-height: 24px; }
  .sy-pt-cur { font-size: 14px; line-height: 20px; }
  .sy-pt-unit {
    font-size: 11px;
    line-height: 16px;
  }
}
</style>
