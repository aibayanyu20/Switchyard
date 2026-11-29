// TypeScript mirror of internal/model (model.go), internal/compiler.ExplainResult,
// internal/linkparse.LineError and the response envelopes in docs/API.md.

/** "direct" | "block" | "node:<id>" */
export type OutboundRef = 'direct' | 'block' | `node:${number}`

/** v0.5: 'gateway' = 旁路由-only device (identified by sourceIps/sourceMacs, not a proxy user) */
export type AccessMethod = 'socks5' | 'http' | 'gateway'

/** v0.5: how a connection reached sing-box */
export type AccessPath = 'proxy' | 'gateway'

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
  /** v0.5 旁路由 identifiers: "192.168.1.23", "192.168.1.0/28", "fd00::23" (server always sends []) */
  sourceIps?: string[]
  /** v0.5 旁路由 identifiers, lowercase colon form (server always sends []) */
  sourceMacs?: string[]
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
  /** v0.5; read-only here: PUT /api/settings ignores it, use gatewayApi.saveSettings */
  gateway?: GatewaySettings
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
  /** v0.5: present when gateway mode is enabled (or was active). Warn when requested && !active. */
  gateway?: GatewayApplyInfo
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
  /** v0.5 旁路由 runtime state */
  gateway?: GatewayState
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
  /** v0.5; absent → [] on create, keep current on update */
  sourceIps?: string[]
  /** v0.5; absent → [] on create, keep current on update */
  sourceMacs?: string[]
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
  /** v0.5: 'gateway' = recent-traffic check (no probe; exitIp/location/colo empty, latencyMs 0) */
  mode?: AccessPath
  /** v0.5 gateway mode: when traffic from this device was last seen (null = never) */
  lastSeen?: string | null
  /** v0.5 gateway mode: source IP of the last captured connection ("" if none) */
  sourceIp?: string
  /** v0.5 gateway mode: currently open captured connections */
  connections?: number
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
  /** v0.5; absent = proxy */
  mode?: AccessPath
  checkedAt: string
}

export interface DeviceActivity {
  online: boolean
  connections: number
  upload: number
  download: number
  lastSeen: string
  /** v0.5: split of `connections` by access path */
  proxyConnections?: number
  gatewayConnections?: number
  /** v0.5: source IP of the most recent captured (旁路由) connection; "" if none */
  sourceIp?: string
  /** v0.5: last time captured (旁路由) traffic was seen; null = never */
  gatewayLastSeen?: string | null
}

export interface ActivityResponse {
  /** v0.5: the running config captures LAN traffic */
  gatewayActive?: boolean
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

// ---- 旁路由 / gateway mode (docs/API.md v0.5) ----

export type GatewayUnknownPolicy = 'allow' | 'block'

export interface GatewaySettings {
  enabled: boolean
  /** "" = auto (interface of the default route) */
  lanInterface: string
  /** [] = auto-detect from lanInterface */
  lanCidrs: string[]
  unknownPolicy: GatewayUnknownPolicy
  unknownOutbound: OutboundRef
  /** resolver used through a node for domains routed to it; "1.1.1.1" | tcp:// | tls:// | https:// */
  remoteDns: string
  /** IPv4 prefix of the tun interface, default "198.18.0.1/30" */
  tunAddress: string
}

export type PreflightStatus = 'ok' | 'warn' | 'fail'

export type PreflightCheckId =
  | 'os' | 'cap_net_admin' | 'tun_device' | 'ip_forward' | 'ipv6_forward'
  | 'nftables' | 'forward_policy' | 'input_policy' | 'singbox' | 'lan' | 'ipv6_leak'

export interface PreflightCheck {
  id: PreflightCheckId | string
  title: string
  status: PreflightStatus
  detail: string
  /** Chinese fix hint (may contain shell commands, newline separated); "" when ok */
  fix: string
}

export interface GatewayPreflight {
  /** no check failed */
  ok: boolean
  checks: PreflightCheck[]
  lanInterface: string
  lanCidrs: string[]
  /** what clients set as gateway + DNS; "" if unknown */
  serverIp: string
  checkedAt: string
}

export interface GatewayState {
  enabled: boolean
  active: boolean
  /** why enabled && !active; "" otherwise */
  error: string
  lanInterface: string
  lanCidrs: string[]
  serverIp: string
}

export interface GatewayApplyInfo {
  /** settings.gateway.enabled */
  requested: boolean
  /** the applied config contains the tun inbound */
  active: boolean
  /** Chinese reason when requested && !active ("" otherwise) */
  error: string
}

export interface DiscoveredClient {
  ip: string
  /** "" if unknown */
  mac: string
  /** usually "" on a side router */
  hostname: string
  vendor: string
  firstSeen: string
  lastSeen: string
  connections: number
  upload: number
  download: number
}

export interface GatewayClientsResponse {
  active: boolean
  clients: DiscoveredClient[]
}

// ---- routing topology (docs/API.md "Routing topology") ----

export interface TopoStats {
  connections: number
  /** bytes of currently open connections */
  upload: number
  download: number
  /** bytes/s, approximate (since the previous poll) */
  upRate: number
  downRate: number
}

export interface TopoLive {
  available: boolean
  polledAt: string | null
  intervalSec: number
  /** live connections whose outbound could not be mapped */
  unmapped: number
}

export type TopoInboundId = 'proxy' | 'gateway'

export interface TopoInbound {
  id: TopoInboundId
  label: string
  listen: string
  port?: number
  enabled: boolean
  active: boolean
  error: string
}

export type TopoRouteLayer = Exclude<ExplainLayer, 'builtin'>

export interface TopoRoute {
  outbound: OutboundRef
  layer: TopoRouteLayer
  /** enabled rules of that layer pointing there; 0 for default */
  rules: number
  /** effective index of the first such rule; -1 for default */
  first: number
}

export type TopoVia = 'proxy' | 'gateway'

export interface TopoFlow extends TopoStats {
  outbound: OutboundRef
  via: TopoVia
}

export type TopoClientMode = 'proxy' | 'gateway' | 'both'

export interface TopoClient {
  /** "device:<id>" | "discovered:<ip>" | "unknown" */
  id: string
  kind: 'device' | 'discovered' | 'unknown'
  deviceId?: number
  name: string
  username?: string
  mode: TopoClientMode
  enabled: boolean
  online: boolean
  sourceIp?: string
  mac?: string
  inbounds: TopoInboundId[]
  routes: TopoRoute[]
  live: TopoFlow[]
  totals: TopoStats
}

export interface TopoOutbound {
  ref: OutboundRef
  kind: 'direct' | 'block' | 'node'
  label: string
  nodeId?: number
  enabled: boolean
  missing: boolean
  protocol?: string
  latencyMs: number | null
  /** distinct clients with a static route to it */
  clients: number
  totals: TopoStats
}

export interface TopoSummary {
  devices: number
  online: number
  discovered: number
  discoveredHidden: number
  nodes: number
  unusedNodes: number
  totals: TopoStats
}

export interface TopologyResponse {
  live: TopoLive
  inbounds: TopoInbound[]
  clients: TopoClient[]
  outbounds: TopoOutbound[]
  summary: TopoSummary
}
