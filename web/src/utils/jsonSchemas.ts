// JSON Schemas for the Monaco JSON editors (rule lists, node outbound). They only add
// squiggles, hover help and completion: parseRulesJson / the node modal's own check and the
// server stay the source of truth, so the schemas are never stricter than those parsers.
// Pure (unit-tested with node:test).

import type { Node } from '../api/types.ts'
import { MAX_RULES } from './layers.ts'
import { MATCHER_CATEGORIES } from './rules.ts'

export type JsonSchema = Record<string, unknown>

const STRING_LIST_ITEMS = { type: ['string', 'number'] }

function code(s: string): string {
  return s.split('、').map(x => `\`${x.trim()}\``).join('、')
}

function matchSchema(): JsonSchema {
  const properties: Record<string, JsonSchema> = {}
  for (const c of MATCHER_CATEGORIES) {
    let items: JsonSchema = STRING_LIST_ITEMS
    if (c.key === 'port')
      items = { anyOf: [{ type: 'integer', minimum: 1, maximum: 65535 }, { type: 'string', pattern: '^\\d+$' }] }
    else if (c.key === 'portRange')
      items = { type: 'string', pattern: '^\\d*:\\d*$', patternErrorMessage: '格式为 a:b、:b 或 a:' }
    const suffix = c.key === 'domainSuffix' ? '（也匹配子域名）' : ''
    properties[c.key] = {
      type: ['array', 'null'],
      items,
      description: `${c.label}，例如 ${c.placeholder}${suffix}`,
      markdownDescription: `${c.label}，例如 ${code(c.placeholder)}${suffix}\n\n写成数组，可以填多个。`,
      defaultSnippets: [{ body: ['$1'] }],
    }
  }
  properties.network = {
    enum: ['', 'tcp', 'udp', null],
    description: '协议：留空 = 都匹配，或 tcp / udp',
    markdownDescription: '协议：`""` 留空 = 都匹配，或 `"tcp"` / `"udp"`',
  }
  return {
    type: 'object',
    minProperties: 1,
    additionalProperties: false,
    properties,
    description: '匹配条件：满足任意一项就算命中',
    markdownDescription: '匹配条件：满足任意一项就算命中，例如 `{ "domainSuffix": ["openai.com"] }`',
  }
}

function ruleSchema(nodes: ReadonlyArray<Pick<Node, 'id' | 'name'>>, relays: ReadonlyArray<{ id: number, name: string }>): JsonSchema {
  return {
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
      id: { type: 'integer', description: '规则编号（可省略，保存时会忽略）' },
      enabled: { type: 'boolean', default: true, description: '是否启用，默认 true' },
      note: { type: 'string', description: '备注，可留空' },
      outbound: {
        description: '命中后怎么走：direct 直连、block 拦截、node:编号 走某个节点，或 relay:编号 从中转机直接出网',
        markdownDescription: '命中后怎么走：`"direct"` 直连、`"block"` 拦截、`"node:编号"` 走某个节点，或 `"relay:编号"` 从中转机直接出网',
        anyOf: [
          { const: 'direct', description: '直连' },
          { const: 'block', description: '拦截' },
          ...nodes.map(n => ({ const: `node:${n.id}`, description: `节点：${n.name}` })),
          ...relays.map(r => ({ const: `relay:${r.id}`, description: `中转机：${r.name}` })),
          {
            type: 'string',
            pattern: '^(?:direct|block|node:\\d+|relay:\\d+)$',
            errorMessage: 'outbound 应为 "direct"、"block"、"node:<编号>" 或 "relay:<编号>"',
            patternErrorMessage: 'outbound 应为 "direct"、"block"、"node:<编号>" 或 "relay:<编号>"',
          },
        ],
      },
      match: matchSchema(),
    },
  }
}

/** Schema for the rule-list JSON (mirrors parseRulesJson in utils/layers.ts and model.RuleMatch). */
export function buildRulesSchema(nodes: ReadonlyArray<Pick<Node, 'id' | 'name'>>, relays: ReadonlyArray<{ id: number, name: string }> = []): JsonSchema {
  const RULE = ruleSchema(nodes, relays)
  return {
    $schema: 'http://json-schema.org/draft-07/schema#',
    oneOf: [
      { type: 'array', items: RULE, maxItems: MAX_RULES },
      { type: 'object', properties: { rules: { type: ['array', 'null'], items: RULE } }, required: ['rules'] },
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
