# Switchyard HTTP API (M1)

Base path `/api`. JSON in and out (`Content-Type: application/json`). Field
names and shapes come from `internal/model` (camelCase JSON tags).

## Conventions

- **Auth**: every endpoint except `POST /api/auth/login`, `GET /api/auth/state`
  and `POST /api/auth/setup` needs the `sy_session` cookie (HttpOnly, SameSite=Lax,
  Path=/, 30-day expiry). Missing/invalid → `401 {"error":"未登录"}`.
- **CSRF**: every non-GET/HEAD/OPTIONS `/api` request (login and setup
  included) must send a body as `Content-Type: application/json` (no
  Content-Type → body must be empty), and when present `Origin` must match
  `Host` (or `X-Forwarded-Host`) and `Sec-Fetch-Site` must be `same-origin` or
  `none`. Otherwise `415` / `403`.
- **Errors**: non-2xx responses are `{"error": "<human message>", "problems": ["..."]}`.
  `problems` is present only for validation errors (400). Status codes: 400
  validation, 401 auth, 404 not found, 409 conflict (duplicate / in use), 500 other.
- **Apply**: every mutating endpoint under nodes, devices and settings saves to
  the DB and then regenerates and applies the sing-box config. Its response
  includes an `apply` object:

  ```json
  "apply": { "ok": true, "versionId": 142, "status": "applied", "error": "" }
  ```

  `status` is one of `applied`, `check_failed`, `start_failed`, `skipped`
  (sing-box binary not available), `invalid` (compile validation failed; error
  lists problems). The DB change is kept even when apply fails; the UI shows a
  banner with `error`. Mutations are serialised server-side (one at a time).

## Auth

| Method & path | Body | Response |
|---|---|---|
| `GET /api/auth/state` | – | `{"setup": bool, "loggedIn": bool}` — `setup=false` means no admin password yet |
| `POST /api/auth/setup` | `{"password"}` (≥ 8 chars) | `204`, sets cookie. 409 if already set up |
| `POST /api/auth/login` | `{"password"}` | `204`, sets cookie; 401 on wrong password (constant-time compare, bcrypt hash) |
| `POST /api/auth/logout` | – | `204`, clears cookie |
| `POST /api/auth/password` | `{"old","new"}` | `204` |

The admin password may also be preset with env `SWITCHYARD_ADMIN_PASSWORD`
(applied on start only if none is stored).

## Status

`GET /api/status` →
```json
{
  "singbox": { "available": true, "version": "sing-box version 1.14.6", "running": true,
               "pid": 4242, "startedAt": "…", "lastError": "" },
  "lastVersion": { "id": 142, "reason": "…", "status": "applied", "error": "", "createdAt": "…" },
  "counts": { "devices": 6, "devicesEnabled": 5, "nodes": 124, "nodesEnabled": 120 },
  "proxy": { "listen": "0.0.0.0", "port": 1080, "publicHost": "192.168.10.2" }
}
```
`lastVersion` is null when no config has been generated yet.

## Nodes

| Method & path | Body | Response |
|---|---|---|
| `GET /api/nodes` | – | `{"nodes": [Node]}` |
| `POST /api/nodes/parse` | `{"text"}` | `{"nodes": [Node], "errors": [LineError]}` — preview only, nothing saved |
| `POST /api/nodes/import` | `{"text", "source"}` | `{"nodes": [Node], "errors": [LineError], "apply"}` — saves every parsed node with `source` |
| `POST /api/nodes` | `{"name","source","outbound","enabled"}` | `{"node": Node, "apply"}` — manual node; `outbound` is a sing-box outbound object (no tag). Allowlisted types only (socks, http, shadowsocks, vmess, trojan, naive, hysteria, vless, tuic, hysteria2, anytls, ssh) with their protocol fields plus safe dial fields; `tor`, `detour`, `domain_resolver`, `netns` and any `*_path` field (local file) are rejected |
| `PUT /api/nodes/{id}` | same as POST | `{"node": Node, "apply"}` |
| `DELETE /api/nodes/{id}` | – | `{"apply"}`; 409 with message naming devices if referenced |
| `POST /api/nodes/latency` | `{"ids": [1,2]}` (empty/missing = all enabled) | `{"results": [{"id":1,"latencyMs":58}, {"id":2,"latencyMs":-1,"error":"timeout"}]}` — tests run concurrently (max 8), 5 s timeout each, results stored on the node. 503 `{"error":"sing-box 未运行"}` if not running |

Only nodes that are referenced by at least one enabled device (default
outbound or rule) or by settings are emitted into the sing-box config —
EXCEPT for latency testing, which needs a tag. Therefore the compiler emits
**every enabled node** as an outbound (tag `node-<id>`); unreferenced nodes cost
nothing at runtime.

## Devices

| Method & path | Body | Response |
|---|---|---|
| `GET /api/devices` | – | `{"devices": [Device]}` (with rules) |
| `GET /api/devices/{id}` | – | `{"device": Device}` |
| `POST /api/devices` | `{"name","note","access","username","password","defaultOutbound","enabled","rules"}` | `{"device", "apply"}` — `password` empty → server generates 16 chars [A-Za-z0-9]; `username` empty → derived from name (lowercase ascii, non-matching chars → "-", dedup with "-2"…), falling back to `dev-<n>` |
| `PUT /api/devices/{id}` | same fields except `rules` (ignored) | `{"device", "apply"}` |
| `PUT /api/devices/{id}/rules` | `{"rules": [Rule]}` | `{"device", "apply"}` — replaces the whole ordered list |
| `POST /api/devices/{id}/password` | – | `{"device", "apply"}` — regenerates password |
| `DELETE /api/devices/{id}` | – | `{"apply"}` |
| `POST /api/devices/{id}/explain` | `{"target": "api.openai.com"}` | `ExplainResult` from `internal/compiler` |

Validation (400 with `problems`): name 1–64 chars; username matches
`^[a-z0-9][a-z0-9_-]{1,31}$`; password 4–64 printable ASCII without `:` or `@`;
outbound refs valid and pointing at existing nodes; each rule non-empty, valid
CIDRs, compilable regexes, ports 1–65535, port ranges `a:b` / `:b` / `a:`,
network in {"", "tcp", "udp"}, geosite/geoip names `^[a-z0-9!@._-]+$`.

## Settings & config

| Method & path | Body | Response |
|---|---|---|
| `GET /api/settings` | – | `{"settings": Settings}` |
| `PUT /api/settings` | `Settings` | `{"settings", "apply"}` |
| `GET /api/config/current` | – | `{"config": "<json text>"}` — freshly compiled from DB (not applied); 400 with problems if invalid |
| `GET /api/config/versions` | – | `{"versions": [ConfigVersion]}` newest first, max 50, no `config` field |
| `GET /api/config/versions/{id}` | – | `{"version": ConfigVersion}` with `config` |
| `POST /api/apply` | – | `{"apply"}` — force regenerate + apply |

## Static files

Everything not under `/api/` is served from the embedded Vue build
(`internal/webui/dist`); unknown paths fall back to `index.html` (SPA history mode).

## Easy-mode additions (v0.2)

These endpoints back the guided UI (onboarding checklist, add-device wizard,
connection check, subscription URL import).

### Server addresses

`GET /api/system/addresses` →
```json
{ "addresses": [ { "ip": "192.168.10.2", "interface": "eth0", "family": "ipv4", "private": true } ],
  "hostname": "vps-1" }
```
Non-loopback, non-link-local unicast addresses of up interfaces, IPv4 first,
private before public. Used to offer one-click `publicHost` choices.

### Device connection check

`POST /api/devices/{id}/check` (no body) →
```json
{
  "ok": true,
  "exitIp": "203.0.113.7",
  "location": "US",          // Cloudflare "loc", "" if unknown
  "colo": "LAX",             // Cloudflare "colo", "" if unknown
  "latencyMs": 412,          // total time of the probe request
  "target": "www.cloudflare.com",
  "outbound": "node:3",      // what compiler.Explain says this device uses for target
  "reason": "无规则命中，使用默认出口",
  "error": ""                // human message when ok=false
}
```
The server makes an HTTPS request to `Settings.exitCheckUrl` **through its own
proxy inbound using this device's username/password** (HTTP proxy CONNECT to
the mixed port on loopback, or on `proxyListen` when that is a specific
non-wildcard IP), 10 s timeout, body ≤ 64 KB. It parses `ip=`/`loc=`/`colo=`
lines, or a bare IP body. Errors: `404` unknown device; `409` device disabled
(`{"error":"设备已停用"}`); `503` sing-box not running. A failed probe (proxy
407, upstream unreachable, block rule…) is still `200` with `ok:false` and a
Chinese `error` explaining the likely cause (e.g. `出口为"拦截"`,
`节点连接失败: …`).

### Subscription URL import

`POST /api/nodes/parse` and `POST /api/nodes/import` additionally accept
`{"url": "https://…", ...}` **instead of** `text` (exactly one of the two;
400 otherwise). The server fetches the URL directly (not through a node):
http/https only, `User-Agent: Settings.subscriptionUa`, 20 s timeout, ≤ 5
redirects, body ≤ 5 MB (413 beyond), then parses it exactly like `text`.
Fetch failures → `502 {"error":"订阅下载失败: …"}`.

Both responses then also include
```json
"subscription": { "url": "https://…", "upload": 1, "download": 2, "total": 3, "expire": 1767225600, "bytes": 12345 }
```
where upload/download/total/expire come from the `subscription-userinfo`
response header (0 when absent; expire is a unix timestamp, 0 = none).
For `text` input `subscription` is omitted. For `import` with `url` and an
empty `source`, source defaults to the URL's host.

## Cards, batch & activity (v0.3)

### Version

`GET /api/status` gains `"version": "v0.3.0"` (build version injected with
`-ldflags "-X main.version=…"`; `"dev"` for local builds). `switchyard -version`
prints it and exits.

### Persisted check result

`Device.lastCheck` (see `model.DeviceCheck`, `null` = never checked) is saved
by every completed `POST /api/devices/{id}/check` (ok or not; not for
404/409/503). The check response itself is unchanged and additionally carries
`"checkedAt"`.

### Device activity (online status)

`GET /api/devices/activity` →
```json
{ "available": true,
  "devices": { "dev-01": { "online": true, "connections": 3, "upload": 1024, "download": 20480,
                            "lastSeen": "2026-11-28T11:40:02Z" } } }
```
Keyed by **username**. The server polls the sing-box Clash API `/connections`
every 10 s in the background and attributes each connection to a device by
the connection metadata's inbound user (verify the exact field name sing-box
1.14 returns; if sing-box does not expose the user, set `available:false` and
return an empty map — the UI then hides online state). `online` = has a live
connection now or `lastSeen` within the last 5 minutes. `upload`/`download`
are bytes of currently open connections. `lastSeen` is kept in memory only
(resets on restart). Devices never seen are absent from the map.

### Batch operations

`POST /api/nodes/batch` `{"ids":[1,2], "action":"enable"|"disable"|"delete"}` →
`{"done":[1], "failed":[{"id":2,"error":"被设备 dev-01 使用，无法删除"}], "apply": …}`
— one apply for the whole batch (`apply` omitted when nothing changed).

`POST /api/devices/batch` `{"ids":[…], "action":"enable"|"disable"|"delete"|"check"}` →
same shape; for `check` there is no apply and the response has
`"results":[{"id":1,"check":{…check response…}}]` (checks run with
concurrency 4; disabled devices are reported in `failed`).

Both: 400 if `ids` empty/over 500 or action unknown; unknown ids go to `failed`
with `"不存在"`.

### Admin password CLI

`switchyard admin-password -data DIR [-init]` reads a new admin password from
stdin (first line, 8–72 bytes), stores its bcrypt hash and exits 0. `-data` is
required; DIR must exist and contain `switchyard.db` (or be empty), otherwise
exit 1 unless `-init` is given — it never silently creates a fresh database.
Exit codes: 0 ok, 1 DB/IO error, 2 usage / bad password. Used by
install.sh and for recovery when the password is lost. Works while the server
is running (SQLite WAL).

## Layered rules (v0.4)

Besides its own rules, a device can inherit two more rule lists. They are
concatenated into one **effective list**; the first *enabled* rule that
matches wins, otherwise the device's `defaultOutbound` is used:

| # | Layer | Source | Applies to a device when |
|---|---|---|---|
| 1 | `device` | `Device.rules` | always |
| 2 | `node` | `Node.rules` of node `X` | `device.defaultOutbound == "node:X"` **and** `device.inheritNodeRules` |
| 3 | `global` | the global rule list | `device.inheritGlobalRules` |
| 4 | `default` | `device.defaultOutbound` | nothing above matched (not a list entry) |

The merge is a plain concatenation (no dedup, no override by key): a device
rule always beats a node rule, which always beats a global rule. Only the
node the device *defaults* to contributes; nodes reached via a rule outbound
do not. Node rules apply even when that node is disabled. The canonical Go
implementation is `model.EffectiveRules(d, nodes, global)`; every consumer
(compiler, explain, check, `effective-rules`) must use it.

Rule shape and matching semantics are exactly `Rule` / `RuleMatch` (see
`internal/model`) in every layer: destination matchers OR-ed; `port` /
`portRange` OR-ed together and AND-ed with destination; `network` AND-ed.
Outbounds: `direct` | `block` | `node:<id>`.

### Changed / new fields

- `Node.rules: [Rule]` — always present in `GET /api/nodes` (`[]` when none).
  Written only by `PUT /api/nodes/{id}/rules`; `POST /api/nodes`,
  `POST /api/nodes/import` and `PUT /api/nodes/{id}` ignore a `rules` field
  (PUT keeps the stored rules). A node's rules may reference that node itself.
- `Device.inheritNodeRules: bool`, `Device.inheritGlobalRules: bool`.
  - `POST /api/devices`: absent → `true`.
  - `PUT /api/devices/{id}`: absent → **keep the current value** (the UI always
    sends both). Validated with the rest of the device; change triggers apply.
  - `POST /api/devices/batch` does not touch them.
- `DeviceCheck.layer` (persisted `lastCheck`) — see check below; omitted for
  checks stored before v0.4.

### Endpoints

| Method & path | Body | Response |
|---|---|---|
| `PUT /api/nodes/{id}/rules` | `{"rules": [Rule]}` | `{"node": Node, "apply"}` — replaces the node's whole ordered list (ids reassigned; `enabled` omitted → true). 404 unknown node |
| `GET /api/rules/global` | – | `{"rules": [Rule]}` (`[]` when none) |
| `PUT /api/rules/global` | `{"rules": [Rule]}` | `{"rules": [Rule], "apply"}` — replaces the whole list |
| `GET /api/devices/{id}/effective-rules` | – | `{"rules": [EffectiveRule], "defaultOutbound": OutboundRef, "inheritNodeRules": bool, "inheritGlobalRules": bool}` |

`PUT /api/settings` is unchanged; global rules are NOT part of `Settings`.

`EffectiveRule`:
```json
{ "layer": "node",            // "device" | "node" | "global"
  "index": 0,                 // 0-based index within that layer's own list
  "rule": { "id": 7, "enabled": true, "match": {"geosite":["netflix"]}, "outbound": "direct", "note": "奈飞直连" },
  "source": { "nodeId": 3, "nodeName": "香港-01" } }   // {} for device/global
```
The list is in evaluation order (device rules, then node rules, then global
rules) and includes disabled rules (the UI greys them; evaluation skips them).
It is computed for disabled devices too. 404 unknown device.

Apply `reason` strings: `修改节点 <name> 的规则（<n> 条）`,
`修改全局规则（<n> 条）`.

### Validation

Same rules as device rules (400 with `problems`): non-empty match, valid
CIDRs, compilable regexes, ports 1–65535, port ranges, network in
{"", "tcp", "udp"}, geosite/geoip names, valid outbound syntax, `node:<id>`
must exist (the node being edited counts), at most 1000 rules per list.
Disabled rules are validated too (same as `PUT /api/devices/{id}/rules`).
Problem prefixes: `全局规则 #<n>: …`, `节点 <name> 规则 #<n>: …`
(1-based `<n>`). The compiler validates every node's rules and the global
rules on every compile whether or not a device inherits them, so a saved
list can never break later compiles; geosite/geoip rule-sets are downloaded
only for names used by rules actually emitted.

### Compiled config

Unchanged invariants: no inbound when there are no enabled devices; the
loopback self-reject rule and the IP-only `sniff` rule come first; then, for
each enabled device (same order as before), every **enabled** rule of its
effective list is emitted as its own sing-box route rule carrying exactly one
`auth_user` (that device's username) — inherited rules are duplicated per
device — followed by that device's fallback rule (`defaultOutbound`), then the
final `reject`. The activity poller's `auth_user=<name>` parsing keeps working.

Go-side shapes (for the backend): `compiler.Input` gains
`GlobalRules []model.Rule` (nodes already carry `Rules`; `api.snapshot` fills
it from `store.GetGlobalRules`). `compiler.Explain` becomes
`Explain(d model.Device, nodes []model.Node, global []model.Rule, target string) ExplainResult`.

### Explain response additions

`POST /api/devices/{id}/explain` evaluates the effective list. Existing fields
keep their meaning for backward compatibility; new fields:

```json
{
  "host": "www.netflix.com", "port": 443, "isIp": false,
  "ruleIndex": -1,            // index into device.rules ONLY when layer=="device", else -1
  "uncertain": [],            // device-layer indices only (as before)
  "outbound": "direct",
  "reason": "命中节点「香港-01」规则 #1：域名后缀 \"netflix.com\"",
  "layer": "node",            // "device" | "node" | "global" | "default" | "builtin"
  "layerIndex": 0,            // index within that layer; -1 for default/builtin
  "effectiveIndex": 2,        // index into effective-rules `rules`; -1 for default/builtin
  "note": "奈飞直连",          // matched rule's note; "" for default/builtin
  "source": { "nodeId": 3, "nodeName": "香港-01" },  // {} unless layer=="node"
  "uncertainEffective": [1]   // effective indices of every rule skipped as uncertain (all layers)
}
```
- `builtin` = decided before any rule: device disabled (`block`) or loopback
  self-reject (`block`).
- `default` = no enabled rule matched; `outbound` = `defaultOutbound`.
- Reason wording: device `命中规则 #<n>：…` (unchanged), node
  `命中节点「<name>」规则 #<n>：…`, global `命中全局规则 #<n>：…`; uncertain
  notes name rules the same way (`设备规则 #2`, `节点规则 #1`, `全局规则 #3`).

### Device check additions

`POST /api/devices/{id}/check` (and batch `check` results) add `layer`,
`layerIndex`, `note`, `source` with the same meaning, from the same explain
call. `lastCheck` persists `layer`.

### Node delete

`DELETE /api/nodes/{id}` and `POST /api/nodes/batch` `delete` refuse (409 /
`failed`) when the node is referenced by any device (default or rule),
`ruleSetDetour`, **another node's rules**, or **the global rules**. Its own
rules referencing itself do not block (they are deleted with it). Message
names every referrer, e.g.
`被设备 dev-01、「节点 香港-01 的规则」、「全局规则」 使用，无法删除`
(batch) and the store's `节点 3 仍被引用 / node 3 is still referenced by
设备 / devices: …; 节点规则 / node rules: 香港-01; 全局规则 / global rules`
(single delete; the API may translate it to the batch wording). Batch items
are checked against the state at the time each item runs.

### Migration (user_version 3)

- `devices`: `ADD COLUMN inherit_node_rules INTEGER NOT NULL DEFAULT 1` and
  `inherit_global_rules INTEGER NOT NULL DEFAULT 1` → existing devices inherit.
- new table `node_rules` (`id`, `node_id REFERENCES nodes(id) ON DELETE CASCADE`,
  `position`, `enabled`, `match`, `outbound`, `note`) + index `(node_id, position)`.
- new table `global_rules` (`id`, `position`, `enabled`, `match`, `outbound`, `note`).
- Rule ids are unique per table only (informational; reassigned on replace).
