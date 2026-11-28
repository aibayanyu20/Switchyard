// TypeScript mirror of internal/model (model.go), internal/compiler.ExplainResult,
// internal/linkparse.LineError and the response envelopes in docs/API.md.

/** "direct" | "block" | "node:<id>" */
export type OutboundRef = 'direct' | 'block' | `node:${number}`

export type AccessMethod = 'socks5' | 'http'

/** sing-box outbound object (without "tag"). */
export type OutboundObject = Record<string, unknown> & { type?: string }

export interface Node {
  id: number
  name: string
  source: string
  protocol: string
  server: string
  port: number
  transport: string
  security: string
  outbound: OutboundObject
  shareLink: string
  enabled: boolean
  /** null = never tested, -1 = timeout / failed */
  latencyMs: number | null
  latencyAt: string | null
  /** v0.4 node rules (applied to devices that exit via this node and inherit). Server always sends []. */
  rules?: Rule[] | null
  createdAt: string
  updatedAt: string
}

export interface RuleMatch {
  domain?: string[]
  domainSuffix?: string[]
  domainKeyword?: string[]
  domainRegex?: string[]
  geosite?: string[]
  geoip?: string[]
  ipCidr?: string[]
  port?: number[]
  portRange?: string[]
  network?: '' | 'tcp' | 'udp'
}

export interface Rule {
  id: number
  enabled: boolean
  match: RuleMatch
  outbound: OutboundRef
  note: string
}

export interface Device {
  id: number
  name: string
  note: string
  access: AccessMethod
  username: string
  password: string
  defaultOutbound: OutboundRef
  enabled: boolean
  rules: Rule[] | null
  /** v0.4: append the default-outbound node's rules after the device rules (server default true) */
  inheritNodeRules?: boolean
  /** v0.4: append the global rules after device + node rules (server default true) */
  inheritGlobalRules?: boolean
  /** last 检测连接 result; null = never checked */
  lastCheck: DeviceCheck | null
  createdAt: string
  updatedAt: string
}

export interface Settings {
  proxyListen: string
  proxyPort: number
  publicHost: string
  dnsDirect: string
  geositeUrl: string
  geoipUrl: string
  ruleSetDetour: OutboundRef
  latencyTestUrl: string
  exitCheckUrl: string
  subscriptionUa: string
  logLevel: string
}

export type ConfigStatus = 'applied' | 'check_failed' | 'start_failed' | 'skipped'
export type ApplyStatus = ConfigStatus | 'invalid'

export interface ConfigVersion {
  id: number
  reason: string
  status: ConfigStatus
  error: string
  config?: string
  createdAt: string
}

export interface ApplyResult {
  ok: boolean
  versionId: number
  status: ApplyStatus
  error: string
}

export interface LineError {
  line: number
  input: string
  error: string
}

export interface ExplainResult {
  host: string
  port: number
  isIp: boolean
  /** 0-based index into device.rules when layer === 'device'; otherwise -1 */
  ruleIndex: number
  outbound: OutboundRef
  reason: string
  /** device-layer indices only (same as before v0.4) */
  uncertain: number[] | null
  /** v0.4: which layer decided */
  layer?: ExplainLayer
  /** v0.4: index within that layer's list; -1 for default/builtin */
  layerIndex?: number
  /** v0.4: index into GET /devices/{id}/effective-rules `rules`; -1 for default/builtin */
  effectiveIndex?: number
  /** v0.4: matched rule's note ("" for default/builtin) */
  note?: string
  /** v0.4: owner node when layer === 'node' */
  source?: RuleSource
  /** v0.4: effective indices of every rule skipped as uncertain (all layers) */
  uncertainEffective?: number[] | null
}

// ---- layered rules (docs/API.md v0.4) ----

export type RuleLayer = 'device' | 'node' | 'global'
export type ExplainLayer = RuleLayer | 'default' | 'builtin'

export interface RuleSource {
  nodeId?: number
  nodeName?: string
}

export interface EffectiveRule {
  layer: RuleLayer
  /** 0-based index within that layer's own list */
  index: number
  rule: Rule
  /** node layer only */
  source: RuleSource
}

export interface EffectiveRulesResponse {
  rules: EffectiveRule[]
  defaultOutbound: OutboundRef
  inheritNodeRules: boolean
  inheritGlobalRules: boolean
}

export interface AuthState {
  setup: boolean
  loggedIn: boolean
}

export interface SingboxStatus {
  available: boolean
  version: string
  running: boolean
  pid: number
  startedAt: string | null
  lastError: string
}

export interface StatusResponse {
  /** build version, "dev" for local builds */
  version: string
  singbox: SingboxStatus
  lastVersion: Omit<ConfigVersion, 'config'> | null
  counts: { devices: number, devicesEnabled: number, nodes: number, nodesEnabled: number }
  proxy: { listen: string, port: number, publicHost: string }
}

export interface LatencyResult {
  id: number
  latencyMs: number
  error?: string
}

/** Body of POST/PUT /api/nodes */
export interface NodeInput {
  name: string
  source: string
  outbound: OutboundObject
  enabled: boolean
}

/** Body of POST /api/devices (PUT ignores rules) */
export interface DeviceInput {
  name: string
  note: string
  access: AccessMethod
  username: string
  password: string
  defaultOutbound: OutboundRef
  enabled: boolean
  rules?: Rule[]
  /** v0.4; absent → true on create, keep current on update */
  inheritNodeRules?: boolean
  /** v0.4; absent → true on create, keep current on update */
  inheritGlobalRules?: boolean
}

export interface ApiErrorBody {
  error: string
  problems?: string[]
}

// ---- easy-mode additions (docs/API.md "Easy-mode additions") ----

export interface ServerAddress {
  ip: string
  interface: string
  family: 'ipv4' | 'ipv6'
  private: boolean
}

export interface AddressesResponse {
  addresses: ServerAddress[]
  hostname: string
}

export interface DeviceCheckResult {
  ok: boolean
  exitIp: string
  location: string
  colo: string
  latencyMs: number
  target: string
  outbound: OutboundRef
  reason: string
  error: string
  checkedAt?: string
  /** v0.4 */
  layer?: ExplainLayer
  layerIndex?: number
  note?: string
  source?: RuleSource
}

export interface SubscriptionInfo {
  url: string
  upload: number
  download: number
  total: number
  /** unix seconds, 0 = none */
  expire: number
  bytes: number
}

// ---- cards, batch & activity (docs/API.md v0.3) ----

export interface DeviceCheck {
  ok: boolean
  exitIp: string
  location: string
  colo: string
  latencyMs: number
  outbound: OutboundRef
  error: string
  /** v0.4; absent for checks stored before v0.4 */
  layer?: ExplainLayer
  checkedAt: string
}

export interface DeviceActivity {
  online: boolean
  connections: number
  upload: number
  download: number
  lastSeen: string
}

export interface ActivityResponse {
  available: boolean
  /** keyed by device username */
  devices: Record<string, DeviceActivity>
}

export type NodeBatchAction = 'enable' | 'disable' | 'delete'
export type DeviceBatchAction = NodeBatchAction | 'check'

export interface BatchResponse {
  done: number[]
  failed: Array<{ id: number, error: string }>
  apply?: ApplyResult
  results?: Array<{ id: number, check: DeviceCheckResult }>
}
