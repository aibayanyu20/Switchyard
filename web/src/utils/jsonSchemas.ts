// JSON Schemas for the Monaco JSON editors (rule lists, node outbound). They only add
// squiggles, hover help and completion: parseRulesJson / the node modal's own check and the
// server stay the source of truth, so the schemas are never stricter than those parsers.
// Pure (unit-tested with node:test).

import type { Node } from '../api/types.ts'
import type { RuleScope } from './ruleDocs.ts'
import type { CondType } from './ruleTree.ts'
import { MAX_BACKUPS } from './failover.ts'
import { MAX_RULES } from './layers.ts'
import { fieldDoc, fieldMarkdown } from './ruleDocs.ts'
import { COND_META, COND_TYPES, MAX_CHILDREN } from './ruleTree.ts'

export type JsonSchema = Record<string, unknown>

const STRING_LIST_ITEMS = { type: ['string', 'number'] }

const MATCH_REF = { $ref: '#/definitions/match' }

/** v0.16: hover text from the shared field docs (utils/ruleDocs.ts), same as the YAML hover */
function docMd(key: string): string | undefined {
  const d = fieldDoc(key)
  return d ? fieldMarkdown(d, 'json') : undefined
}

function condSchema(t: CondType): JsonSchema {
  const meta = COND_META[t]
  const help = `${meta.label}。${meta.example}`
  switch (meta.value) {
    case 'bool':
      return { type: ['boolean', 'null'], description: help, markdownDescription: docMd(t) }
    case 'string':
      // never stricter than parseRulesJson: "" and null mean "not set"
      return { enum: ['', ...meta.options!.map(o => o.value), null], description: `${help}（留空 = 都匹配）`, markdownDescription: docMd(t), markdownEnumDescriptions: ['不限制', ...meta.options!.map(o => o.label), '不限制'] }
    case 'int':
      return { enum: [0, 4, 6, null], description: `${help}（4 或 6）`, markdownDescription: docMd(t), markdownEnumDescriptions: ['不限制', 'IPv4', 'IPv6', '不限制'] }
  }
  let items: JsonSchema = STRING_LIST_ITEMS
  if (meta.value === 'ints')
    items = { anyOf: [{ type: 'integer', minimum: 1, maximum: 65535 }, { type: 'string', pattern: '^\\d+$' }] }
  else if (t === 'portRange' || t === 'sourcePortRange')
    items = { type: 'string', pattern: '^\\d*:\\d*$', patternErrorMessage: '格式为 a:b、:b 或 a:' }
  else if (meta.options)
    items = { enum: meta.options.map(o => o.value), markdownEnumDescriptions: meta.options.map(o => o.label) }
  return {
    type: ['array', 'null'],
    items,
    description: help,
    markdownDescription: docMd(t),
    defaultSnippets: [{ body: ['$1'] }],
  }
}

/** Recursive `match` schema (v0.9: every COND_META condition, invert, logical). */
function matchSchema(): JsonSchema {
  const properties: Record<string, JsonSchema> = {}
  for (const t of COND_TYPES)
    properties[t] = condSchema(t)
  properties.invert = { type: ['boolean', 'null'], description: '反过来：不满足这些条件时才生效', markdownDescription: docMd('invert') }
  properties.logical = {
    type: ['object', 'null'],
    description: '组合条件：mode 为 and（同时满足全部）或 or（满足任意一组），rules 是子条件；使用时其他条件要放进 rules 里',
    markdownDescription: docMd('logical'),
    required: ['mode', 'rules'],
    additionalProperties: false,
    properties: {
      mode: { enum: ['and', 'or'], markdownEnumDescriptions: ['同时满足全部（并且）', '满足任意一组（或者）'], markdownDescription: docMd('logical.mode') },
      rules: { type: 'array', minItems: 1, maxItems: MAX_CHILDREN, items: MATCH_REF, markdownDescription: docMd('logical.rules') },
    },
    defaultSnippets: [{ label: '组合条件', body: { mode: '${1|and,or|}', rules: [{ domainSuffix: ['$2'] }, { port: ['$3'] }] } }],
  }
  return {
    type: 'object',
    minProperties: 1,
    additionalProperties: false,
    properties,
    description: '匹配条件：同一类里写多个值，命中任意一个就算；不同类要同时满足',
    markdownDescription: docMd('match'),
  }
}

function ruleSchema(nodes: ReadonlyArray<Pick<Node, 'id' | 'name'>>, relays: ReadonlyArray<{ id: number, name: string }>, scope?: RuleScope): JsonSchema {
  const schema: JsonSchema = {
    type: 'object',
    required: ['match', 'outbound'],
    // parseRulesJson ignores unknown per-rule keys (only `match` is strict)
    additionalProperties: true,
    defaultSnippets: [{
      label: '新规则',
      description: '一条空规则',
      body: { note: '$1', match: { domainSuffix: ['$2'] }, outbound: '${3:direct}' },
    }],
    properties: {
      // never stricter than validateRulesValue (code mode): id is ignored whatever it is,
      // enabled / note accept null (= default)
      id: { description: '规则编号（可省略，保存时会忽略）', markdownDescription: docMd('id') },
      enabled: { type: ['boolean', 'null'], default: true, description: '是否启用，默认 true', markdownDescription: docMd('enabled') },
      note: { type: ['string', 'null'], description: '备注，可留空', markdownDescription: docMd('note') },
      outbound: {
        description: '命中后怎么走：direct 直连、block 拦截、drop 静默拦截、node:编号 走某个节点，或 relay:编号 从中转机直接出网',
        markdownDescription: docMd('outbound'),
        anyOf: [
          { const: 'direct', description: '直连' },
          { const: 'block', description: '拦截（立即断开）' },
          { const: 'drop', description: '拦截（静默丢弃）' },
          ...nodes.map(n => ({ const: `node:${n.id}`, description: `节点：${n.name}` })),
          ...relays.map(r => ({ const: `relay:${r.id}`, description: `中转机：${r.name}` })),
          {
            type: 'string',
            pattern: '^(?:direct|block|drop|node:\\d+|relay:\\d+)$',
            errorMessage: 'outbound 应为 "direct"、"block"、"drop"、"node:<编号>" 或 "relay:<编号>"',
            patternErrorMessage: 'outbound 应为 "direct"、"block"、"drop"、"node:<编号>" 或 "relay:<编号>"',
          },
        ],
      },
      backups: {
        type: ['array', 'null'],
        maxItems: MAX_BACKUPS,
        uniqueItems: true,
        description: '备用节点（可选）：主节点不可用时按顺序切换，恢复后自动切回；只能是 node:编号 或 relay:编号，且主出口也得是节点或中转机',
        markdownDescription: docMd('backups'),
        items: {
          anyOf: [
            ...nodes.map(n => ({ const: `node:${n.id}`, description: `节点：${n.name}` })),
            ...relays.map(r => ({ const: `relay:${r.id}`, description: `中转机：${r.name}` })),
            {
              type: 'string',
              pattern: '^(node|relay):[1-9][0-9]*$',
              errorMessage: '备用节点应为 "node:<编号>" 或 "relay:<编号>"',
              patternErrorMessage: '备用节点应为 "node:<编号>" 或 "relay:<编号>"',
            },
          ],
        },
      },
      match: { ...MATCH_REF, markdownDescription: docMd('match') },
    },
  }
  // v0.16: 前置 / 后置 only exists for global rules (code mode); never stricter than the parser
  if (scope === 'global')
    (schema.properties as Record<string, JsonSchema>).stage = { enum: ['pre', '', 'post', null], markdownDescription: docMd('stage'), markdownEnumDescriptions: ['前置：比设备自己的规则先检查', '后置（同不写）', '后置（同不写）', '后置'] }
  return schema
}

/**
 * Schema for the rule-list JSON (mirrors validateRulesValue in utils/layers.ts and
 * model.RuleMatch). v0.16: code mode writes the `{ "rules": [...] }` document form; a bare
 * list and null are still accepted.
 */
export function buildRulesSchema(nodes: ReadonlyArray<Pick<Node, 'id' | 'name'>>, relays: ReadonlyArray<{ id: number, name: string }> = [], opts: { scope?: RuleScope } = {}): JsonSchema {
  const RULE = ruleSchema(nodes, relays, opts.scope)
  return {
    $schema: 'http://json-schema.org/draft-07/schema#',
    definitions: { match: matchSchema() },
    // array first (older callers read oneOf[0].items); the { rules } document form that code
    // mode writes carries the default snippet
    oneOf: [
      { type: 'array', items: RULE, maxItems: MAX_RULES },
      {
        type: 'object',
        properties: { rules: { type: ['array', 'null'], items: RULE, maxItems: MAX_RULES, markdownDescription: docMd('rules') } },
        required: ['rules'],
        defaultSnippets: [{ label: '规则文档', body: { rules: [{ match: { domainSuffix: ['$1'] }, outbound: '${2:direct}' }] } }],
      },
      { type: 'null' },
    ],
  }
}

export const OUTBOUND_TYPES: readonly string[] = [
  'socks',
  'http',
  'shadowsocks',
  'vmess',
  'vless',
  'trojan',
  'hysteria',
  'hysteria2',
  'tuic',
  'anytls',
  'wireguard',
  'ssh',
  'shadowtls',
]

/** Types that accept `server_ports` (port hopping) in place of `server_port`. */
const PORT_HOPPING_TYPES: ReadonlySet<string> = new Set(['hysteria', 'hysteria2'])

/** Light schema for a sing-box outbound (other sing-box fields are never flagged). */
export function buildOutboundSchema(): JsonSchema {
  return {
    $schema: 'http://json-schema.org/draft-07/schema#',
    type: 'object',
    required: ['type'],
    additionalProperties: true,
    properties: {
      type: {
        type: 'string',
        minLength: 1,
        examples: [...OUTBOUND_TYPES],
        description: 'sing-box 出站类型',
        markdownDescription: 'sing-box 出站类型，例如 `socks`、`shadowsocks`、`vless`',
      },
      tag: { not: {}, description: '不要填写 tag，系统会自动分配', errorMessage: '不要填写 "tag"，由系统分配' },
      server: { type: 'string', minLength: 1, description: '服务器地址（域名或 IP）' },
      server_port: { type: 'integer', minimum: 1, maximum: 65535, description: '服务器端口' },
      server_ports: {
        type: ['array', 'string'],
        description: '端口跳跃范围（hysteria / hysteria2），例如 ["20000:30000"]',
      },
    },
    allOf: [
      {
        if: { properties: { type: { enum: OUTBOUND_TYPES.filter(t => !PORT_HOPPING_TYPES.has(t) && t !== 'wireguard') } }, required: ['type'] },
        then: { required: ['server', 'server_port'] },
      },
      {
        // hysteria / hysteria2 may use port hopping (server_ports) instead of server_port
        if: { properties: { type: { enum: [...PORT_HOPPING_TYPES] } }, required: ['type'] },
        then: {
          required: ['server'],
          anyOf: [{ required: ['server_port'] }, { required: ['server_ports'] }],
        },
      },
    ],
  }
}
