// One health verdict for the whole app. Sidebar HealthPill, ApplyStatus, the home HealthHero,
// System and onboarding all read only this. Pure (unit-tested with node:test).

import type { ApplyResult, Node, StatusResponse } from '../api/types.ts'
import type { ApplyAction } from './applyErrors.ts'
import { APPLY_ACTION_LABELS, HELD_ACTIONS, HELD_TITLE, mapApplyError } from './applyErrors.ts'

export type HealthLevel = 'ok' | 'warn' | 'bad' | 'unknown'

/** apply actions plus: restart (re-apply), retest (test all nodes), importNode, gateway (open 旁路由) */
export type HealthActionKey = ApplyAction | 'restart' | 'retest' | 'importNode' | 'gateway'

export interface HealthAction { key: HealthActionKey, label: string }

export interface Issue {
  id: 'singbox' | 'apply' | 'proxy' | 'nodes' | 'gateway'
  title: string
  detail?: string
  actions: HealthAction[]
  level: 'warn' | 'bad'
}

export interface Health {
  level: HealthLevel
  /** 一切正常 / 有 {n} 个问题 / 代理服务没在运行 / 状态未知 (or the single issue's title) */
  title: string
  issues: Issue[]
}

const act = (key: HealthActionKey, label?: string): HealthAction => ({
  key,
  label: label ?? (APPLY_ACTION_LABELS as Record<string, string>)[key] ?? key,
})

export interface HealthExtra {
  nodes?: readonly Pick<Node, 'enabled' | 'latencyMs'>[]
}

type StatusLike = Partial<Pick<StatusResponse, 'singbox' | 'lastVersion' | 'gateway'>> & {
  proxy?: Partial<StatusResponse['proxy']>
}

export function computeHealth(
  status: StatusLike | null | undefined,
  lastApply?: Pick<ApplyResult, 'ok' | 'status' | 'error' | 'held' | 'versionId' | 'gateway'> | null,
  extra: HealthExtra = {},
): Health {
  if (!status)
    return { level: 'unknown', title: '状态未知', issues: [] }
  const issues: Issue[] = []

  const sb = status.singbox
  const notRunning = !!sb && !sb.running
  if (notRunning) {
    issues.push({
      id: 'singbox',
      title: '代理服务没在运行',
      detail: sb!.available ? (sb!.lastError || undefined) : '没有找到 sing-box 程序',
      actions: [act('restart', '重新启动')],
      level: 'bad',
    })
  }

  // the most recent apply: this session's result if newer than the persisted lastVersion
  const lv = status.lastVersion
  const mine = lastApply && (!lv || lastApply.versionId >= lv.id) ? lastApply : null
  const applyStatus: string | undefined = (mine ?? lv)?.status
  const applyErr = (mine ?? lv)?.error ?? ''
  if ((mine ?? lv)?.held) {
    issues.push({ id: 'apply', title: HELD_TITLE, detail: applyErr, actions: HELD_ACTIONS.map(a => act(a)), level: 'warn' })
  }
  else if (applyStatus && applyStatus !== 'applied' && applyStatus !== 'skipped') {
    const m = mapApplyError(applyErr)
    issues.push({
      id: 'apply',
      title: `配置没有生效：${m.title}`,
      detail: m.reason,
      actions: m.actions.map(a => act(a)),
      level: 'bad',
    })
  }

  if (status.proxy?.listening === false && !notRunning) {
    issues.push({
      id: 'proxy',
      title: status.proxy.port ? `代理端口 ${status.proxy.port} 没在监听` : '代理端口没在监听',
      actions: [act('port'), act('restart', '重新启动')],
      level: 'bad',
    })
  }

  const enabled = (extra.nodes ?? []).filter(n => n.enabled)
  if (enabled.length && enabled.every(n => n.latencyMs !== null && n.latencyMs !== undefined && n.latencyMs < 0)) {
    issues.push({
      id: 'nodes',
      title: '所有节点都连不上',
      detail: '设备暂时上不了网。先重新测速，还不行就导入新的节点。',
      actions: [act('retest', '重新测速'), act('importNode', '导入新节点')],
      level: 'warn',
    })
  }

  const gwWanted = mine?.gateway ? mine.gateway.requested && !mine.gateway.active : !!status.gateway?.enabled && !status.gateway.active
  if (gwWanted) {
    issues.push({
      id: 'gateway',
      title: '旁路由还没生效',
      detail: (mine?.gateway?.error || status.gateway?.error) || undefined,
      actions: [act('gateway', '查看旁路由')],
      level: 'warn',
    })
  }

  if (!issues.length)
    return { level: 'ok', title: '一切正常', issues }
  const level: HealthLevel = issues.some(i => i.level === 'bad') ? 'bad' : 'warn'
  const title = notRunning ? '代理服务没在运行' : issues.length === 1 ? issues[0]!.title : `有 ${issues.length} 个问题`
  return { level, title, issues }
}
