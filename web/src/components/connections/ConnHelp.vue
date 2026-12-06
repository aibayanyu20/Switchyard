<script setup lang="ts">
import { QuestionCircleOutlined } from '@antdv-next/icons'
import { CONN_LIMITS } from '@/utils/connections'

/** v0.32 the (?) next to the 连接 title: what the page shows and what it cannot see */
</script>

<template>
  <a-popover trigger="click" placement="bottomLeft" title="这一页能看到什么">
    <template #content>
      <div class="sy-ch">
        <p class="sy-ch-p">
          「正在连接」是现在开着的连接，每秒刷新；「已结束」是刚断开的连接和它们用掉的流量；「请求日志」是每一次访问走了哪条线路，连很快就断开的也在。失败的请求在「请求日志」里有两行：先是走了哪条线路，再是「失败：原因」。在手机上点一下目标可以看详情。
        </p>
        <p class="sy-ch-p">
          「已结束」和「请求日志」默认还会按天保存到硬盘（保留 7 天、最多 512 MB），在「日期」里能翻看以前的记录；在「记录设置」里能改保留天数和上限，或者清空。这些就是家里的上网记录，不会放进备份。
        </p>
        <div class="sy-ch-h">
          看不到的
        </div>
        <ul class="sy-ch-list">
          <li v-for="(t, i) in CONN_LIMITS" :key="i">
            {{ t }}
          </li>
        </ul>
      </div>
    </template>
    <a-button type="text" size="small" class="sy-ch-btn" aria-label="这一页能看到什么">
      <template #icon>
        <QuestionCircleOutlined />
      </template>
    </a-button>
  </a-popover>
</template>

<style scoped>
.sy-ch {
  max-width: 360px;
  font-size: 13px;
  line-height: 20px;
  color: var(--sy-fg);
}
.sy-ch-p { margin: 0 0 8px; }
.sy-ch-h {
  margin-bottom: 4px;
  font-weight: 600;
}
.sy-ch-list {
  margin: 0;
  padding-inline-start: 18px;
  color: var(--sy-muted);
}
.sy-ch-list > li + li { margin-top: 4px; }
.sy-ch-btn { color: var(--sy-faint); }
</style>
