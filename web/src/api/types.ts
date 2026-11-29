// TypeScript mirror of internal/model (model.go), internal/compiler.ExplainResult,
// internal/linkparse.LineError and the response envelopes in docs/API.md.

/** "direct" | "block" | "node:<id>" | "relay:<id>" (v0.7: exit straight from a 中转机) */
export type OutboundRef = 'direct' | 'block' | `node:${number}` | `relay:${number}`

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
  /** v0.7: chained through this 中转机 (null = direct) */
  relayId: number | null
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
  /** v0.7: prefix prepended to GitHub download URLs ("" or https://…/) */
  githubMirror?: string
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
  /** v0.7: the chosen exit goes through (or is) this relay; omitted when 0 */
  relayId?: number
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
  /** v0.8: setup must come from the setup link (request is not from loopback) */
  needsToken?: boolean
  /** v0.8: admin username, present only when loggedIn */
  username?: string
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
  counts: { devices: number, devicesEnabled: number, nodes: number, nodesEnabled: number, relays?: number, relaysReady?: number }
  proxy: { listen: string, port: number, publicHost: string, /** v0.8: false when the proxy port is not accepting connections */ listening?: boolean }
}

export interface LatencyResult {
  id: number
  latencyMs: number
  error?: string
  /** v0.7: measured through this relay */
  relayId?: number
}

/** Body of POST/PUT /api/nodes */
export interface NodeInput {
  name: string
  source: string
  outbound: OutboundObject
  enabled: boolean
  /** v0.7: send only when changed. absent = keep (create: none), null / 0 = clear */
  relayId?: number | null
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
  /** v0.7 relay endpoints: machine-readable error code */
  code?: string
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

export type NodeBatchAction = 'enable' | 'disable' | 'delete' | 'setRelay' | 'clearRelay'
export type DeviceBatchAction = 'enable' | 'disable' | 'delete' | 'check'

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
  /** v0.7 'relay' = a relay:N ref used as an exit */
  kind: 'direct' | 'block' | 'node' | 'relay'
  label: string
  nodeId?: number
  /** v0.7: node outbounds → the relay they chain through (null = direct); relay outbounds → N */
  relayId?: number | null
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
  /** v0.7: length of TopologyResponse.relays */
  relays?: number
  totals: TopoStats
}

/** v0.7: a relay that carries chained nodes and/or is used as an exit */
export interface TopoRelay {
  id: number
  ref: `relay:${number}`
  name: string
  host: string
  status: RelayStatus
  enabled: boolean
  /** chained node outbounds in this topology */
  nodeIds: number[]
  /** relay:N itself is an exit somewhere */
  asOutbound: boolean
  latencyMs: number | null
  totals: TopoStats
}

export interface TopologyResponse {
  live: TopoLive
  inbounds: TopoInbound[]
  clients: TopoClient[]
  outbounds: TopoOutbound[]
  /** v0.7 (absent on older servers) */
  relays?: TopoRelay[]
  summary: TopoSummary
}

// ---- 中转机 / relays (docs/API.md v0.7) ----

export type RelayStatus = 'new' | 'deploying' | 'ready' | 'failed' | 'unreachable'
export type RelayAuthType = 'password' | 'key'

export interface Relay {
  id: number
  name: string
  host: string
  sshPort: number
  sshUser: string
  authType: RelayAuthType
  hasCredentials: boolean
  /** "SHA256:…"; "" = not trusted yet */
  hostKeyFingerprint: string
  /** address the panel dials for the relay inbound; "" = host */
  serverAddress: string
  protocol: string
  method: string
  listenPort: number
  hasKey: boolean
  status: RelayStatus
  statusMessage: string
  arch: string
  os: string
  singBoxVersion: string
  upgradeAvailable: boolean
  deployedAt: string | null
  lastCheckAt: string | null
  /** -1 = failed */
  lastDelayMs: number | null
  enabled: boolean
  nodeCount: number
  activeJobId: string | null
  createdAt: string
  updatedAt: string
}

/** write-only; never returned by the server */
export interface RelayCredentials {
  password?: string
  privateKey?: string
  passphrase?: string
  sudoPassword?: string
}

export interface RelayIssue {
  code: string
  message: string
}

export interface RelayProbeSystem {
  os: string
  osPretty: string
  arch: string
  rawArch: string
  systemd: boolean
  privilege: 'root' | 'sudo-nopasswd' | 'sudo-password' | string
  freeMb: number
  firewall: 'ufw' | 'firewalld' | 'iptables-drop' | ''
  clockSkewSec: number
  ipv6: boolean
  installedVersion: string
  otherOwner: boolean
  port: number
  portBusy: boolean
}

export interface RelayProbeRequest {
  relayId?: number
  host?: string
  sshPort?: number
  sshUser?: string
  authType?: RelayAuthType
  credentials?: RelayCredentials
  hostKeyFingerprint?: string
  listenPort?: number
  retrust?: boolean
}

export interface RelayProbeOk {
  ok: true
  fingerprint: string
  trusted: boolean
  system: RelayProbeSystem
  blockers: RelayIssue[]
  warnings: RelayIssue[]
}

export interface RelayProbeFail {
  ok: false
  code: string
  error: string
  hint?: string
  fingerprint?: string
  expectedFingerprint?: string
}

export type RelayProbeResponse = RelayProbeOk | RelayProbeFail

export interface RelayCreateInput {
  name: string
  host: string
  sshPort: number
  sshUser: string
  authType: RelayAuthType
  hostKeyFingerprint: string
  serverAddress: string
  listenPort: number
  enabled: boolean
  saveCredentials: boolean
  credentials?: RelayCredentials
}

/** PUT /api/relays/{id}: every field optional (absent = keep); listenPort is not accepted */
export interface RelayUpdateInput {
  name?: string
  host?: string
  sshPort?: number
  sshUser?: string
  authType?: RelayAuthType
  serverAddress?: string
  enabled?: boolean
  hostKeyFingerprint?: string
  saveCredentials?: boolean
  credentials?: RelayCredentials
}

export type RelayBinarySource = 'auto' | 'local' | 'remote'

export interface RelayDeployInput {
  credentials?: RelayCredentials
  /** absent = keep current; 0 = pick a new random port */
  listenPort?: number
  binarySource?: RelayBinarySource
}

export interface RelayUninstallInput {
  credentials?: RelayCredentials
  removeRecord?: boolean
  detach?: boolean
}

export type StepStatus = 'pending' | 'running' | 'done' | 'warn' | 'failed' | 'skipped'
export type JobStatus = 'running' | 'succeeded' | 'failed' | 'canceled'
export type JobKind = 'deploy' | 'uninstall' | 'suggest'

export interface RelayJobStep {
  id: string
  title: string
  status: StepStatus
  message: string
  log: string
  progress: { done: number, total: number } | null
  startedAt: string | null
  endedAt: string | null
  durationMs: number
}

export interface DeployResult {
  listenPort: number
  singBoxVersion: string
  arch: string
  os: string
  tcpOk: boolean
  /** -1 = failed */
  delayMs: number
}

export interface SuggestProbe {
  ok: boolean
  latencyMs: number
  error: string
}

export type SuggestRecommend = 'relay' | 'direct' | 'either' | 'unreachable'

export interface SuggestItem {
  nodeId: number
  name: string
  protocol: string
  currentRelayId: number | null
  direct: SuggestProbe
  viaRelay: SuggestProbe
  recommend: SuggestRecommend
  faster: 'direct' | 'relay' | ''
  udp: boolean
}

export interface SuggestResult {
  relayId: number
  testUrl: string
  items: SuggestItem[]
  /** candidate nodes; > items.length when truncated */
  total?: number
  /** default selection exceeded 200 nodes: only the first 200 were tested */
  truncated?: boolean
}

export interface RelayJob {
  id: string
  relayId: number
  kind: JobKind
  status: JobStatus
  current: string
  code: string
  error: string
  hint: string
  steps: RelayJobStep[]
  startedAt: string
  finishedAt: string | null
  /** deploy → DeployResult, suggest → SuggestResult */
  result: DeployResult | SuggestResult | null
  /** deliberately not "apply", so polling never fires the global banner */
  applyResult: ApplyResult | null
}

export interface RelayBinaryItem {
  arch: 'amd64' | 'arm64' | string
  cached: boolean
  size: number
  /** the pin */
  sha256: string
}

export interface RelayBinaries {
  version: string
  mirror: string
  items: RelayBinaryItem[]
}

export interface RelayTestResponse {
  relay: Relay
  tcp: { ok: boolean, error: string }
  delay: SuggestProbe
}
