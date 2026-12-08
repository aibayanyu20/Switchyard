# Switchyard HTTP API (M1)

Base path `/api`. JSON in and out (`Content-Type: application/json`). Field
names and shapes come from `internal/model` (camelCase JSON tags).

## Conventions

- **Auth**: every endpoint except `POST /api/auth/login`, `GET /api/auth/state`,
  `POST /api/auth/setup`, `POST /api/auth/setup/check` and `POST /api/auth/logout`
  needs the `sy_session` cookie (HttpOnly, SameSite=Lax,
  Path=/, 30-day expiry). Missing/invalid → `401 {"error":"未登录"}`.
- **CSRF**: every non-GET/HEAD/OPTIONS `/api` request (login and setup
  included) must send a body as `Content-Type: application/json` (no
  Content-Type → body must be empty), and when present `Origin` must match
  `Host` (or `X-Forwarded-Host`) and `Sec-Fetch-Site` must be `same-origin` or
  `none`. Otherwise `415` / `403`.
- **Errors**: non-2xx responses are `{"error": "<human message>", "code": "...", "problems": ["..."]}`.
  `problems` is present only for validation errors (400). `code` (v0.8) is a
  machine-readable reason, currently set by the auth endpoints:
  `token_invalid`, `token_expired`, `already_setup`, `bad_credentials`,
  `wrong_password`, `throttled`, `invalid`. Status codes: 400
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
  banner with `error`. `held: true` (absent otherwise, only with
  `start_failed`): nothing is wrong with the change, a rule set it needs is not
  downloaded yet (see "Local copies"); the previous config runs on and the
  change is applied by itself. Config versions (`lastVersion` of
  `GET /api/status`, `/api/config/versions`) carry the same field. Mutations
  are serialised server-side (one at a time).

## Auth

| Method & path | Body | Response |
|---|---|---|
| `GET /api/auth/state` | – | `{"setup": bool, "loggedIn": bool, "needsToken": bool, "username"?: string}` — `setup=false`: no admin account yet. `needsToken`: setup requires the setup token (always equal to `!setup`). `username` only when `loggedIn` |
| `POST /api/auth/setup/check` | `{"token"}` | `200 {"valid": bool, "expired": bool}` (a wrong token is `valid:false, expired:false`). `409 already_setup` once an account exists. Throttled |
| `POST /api/auth/setup` | `{"username"?, "password", "token"?}` | `204`, sets the session cookie and consumes the token. Missing/blank `username` = `admin`. `400 invalid` (username / password rules, `problems` set); `403 token_invalid` 「设置链接无效」 / `403 token_expired` 「设置链接已过期」 (only when the token is required); `409 already_setup` 「已经设置过管理员账号」; `429 throttled` |
| `POST /api/auth/login` | `{"username"?, "password"}` | `204`, sets cookie. `401 bad_credentials` 「用户名或密码不对」 for a wrong username or password (one generic message). Without `username` only the password is checked (pre-v0.8 scripts). Username compare is case-insensitive. `429 throttled` |
| `POST /api/auth/logout` | – | `204`, clears cookie |
| `POST /api/auth/account` | `{"old", "username"?, "new"?}` | `204`; at least one of `username` / `new` (else `400 invalid`). `401 wrong_password` 「当前密码不对」 — this 401 does **not** mean "logged out" (the UI must not redirect to the login page). On success every *other* session is dropped, the current one stays. `429 throttled` |
| `POST /api/auth/password` | `{"old","new"}` | `204` (pre-v0.8 alias of `account` with only `new`; a wrong `old` stays `400` 「原密码错误」) |

- **Username**: trimmed, then `^[A-Za-z0-9_-]{3,32}$` (「用户名需要 3–32 位，只能用字母、数字、- 或 _」),
  stored as entered, compared case-insensitively. Installs from before v0.8 have
  no stored username: it reads as `admin`.
- **Password**: 8–72 bytes (bcrypt).
- **Setup token**: while no account exists, the server creates a random token
  (24 bytes, base64url, 32 chars) at boot, valid 24 h, and prints
  `http://<ip>:<port>/setup?token=<token>` to stderr (and logs it). A valid
  token is reused across restarts; an expired one is replaced only at boot or
  by `switchyard setup-link` (`-new` rotates it). It is consumed by a
  successful setup. `switchyard admin-password` needs no token.
- **No loopback exemption**: setup needs the token even from `127.0.0.1`. A
  tunnel (frp, SSH -R) or a reverse proxy that adds no forwarding headers
  makes remote visitors look local, so the peer address proves nothing.
- **Throttle**: login, setup, setup/check and account share one per-IP bucket:
  5 failures (wrong password / username / token) within a minute →
  `429 {"code":"throttled"}` with `Retry-After: <seconds>` (≥ 1).

The admin account may also be preset with env `SWITCHYARD_ADMIN_PASSWORD`
(+ optional `SWITCHYARD_ADMIN_USERNAME`, default `admin`), applied on start only
if none is stored; an invalid username skips seeding (the setup link is printed
instead).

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

v0.16: `Device.backupOutbounds` (备用节点 for `defaultOutbound`) and
`Rule.backups`; see "备用节点 / failover (v0.16)".

## Settings & config

| Method & path | Body | Response |
|---|---|---|
| `GET /api/settings` | – | `{"settings": Settings}` |
| `PUT /api/settings` | `Settings` | `{"settings", "apply"}` |
| `GET /api/config/current` | – | `{"config": "<json text>"}` — freshly compiled from DB (not applied); 400 with problems if invalid |
| `GET /api/config/versions` | – | `{"versions": [ConfigVersion]}` newest first, max 50, no `config` field |
| `GET /api/config/versions/{id}` | – | `{"version": ConfigVersion}` with `config` |
| `POST /api/apply` | – | `{"apply"}` — force regenerate + apply; restarts sing-box even when the config did not change |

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

**v0.13 `fetchServerId`** (download via 我的服务器): New optional field **`fetchServerId`** (number; 0 or absent = download directly). It applies only with `"url"`: the subscription is downloaded **through that server (我的服务器)** using its saved SSH login, and the server resolves the hostname. It is independent of `relayId`, which still means "every imported node goes through this relay".

- 400: the server does not exist, has no saved SSH credentials (`不能经服务器 X 下载订阅：没有保存 SSH 凭据`), or has no confirmed host key.
- 502: the SSH connection or the download through it failed (`经服务器 X 下载失败：…`, `订阅下载失败（经服务器 X）: …`). The panel **never** falls back to a direct download.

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

v0.16 live speed (see "实时网速 / live device speed (v0.16)"): every device
also carries `upRate` / `downRate` (bytes/s), the top level carries
`intervalSec` and `polledAt`, and `?fast=1` asks for a 2 s poll cadence.

### Routing topology

`GET /api/topology` (optional `?device=<id>`) → the data behind the 路由拓扑
page: every client's static routing plus the live client→outbound flows of
the activity poller's last poll (no extra Clash API call per request).
```json
{ "live": { "available": true, "polledAt": "2026-11-28T11:40:02Z", "intervalSec": 10, "unmapped": 0 },
  "inbounds": [ { "id": "proxy", "label": "代理端口", "listen": "0.0.0.0", "port": 1080, "enabled": true, "active": true, "error": "" },
                { "id": "gateway", "label": "旁路由", "listen": "192.168.1.5", "enabled": true, "active": false, "error": "…" } ],
  "clients": [ { "id": "device:3", "kind": "device", "deviceId": 3, "name": "laptop", "username": "laptop",
                 "mode": "proxy", "enabled": true, "online": true, "sourceIp": "", "inbounds": ["proxy"],
                 "routes": [ { "outbound": "node:2", "layer": "device", "rules": 2, "first": 0 },
                             { "outbound": "direct", "layer": "global", "rules": 5, "first": 2 },
                             { "outbound": "node:2", "layer": "default", "rules": 0, "first": -1 } ],
                 "live": [ { "outbound": "node:2", "via": "proxy", "connections": 3, "upload": 1024,
                             "download": 20480, "upRate": 120, "downRate": 4096 } ],
                 "totals": { "connections": 3, "upload": 1024, "download": 20480, "upRate": 120, "downRate": 4096 } } ],
  "outbounds": [ { "ref": "direct", "kind": "direct", "label": "直连", "enabled": true, "missing": false,
                   "latencyMs": null, "clients": 1, "totals": { … } } ],
  "summary": { "devices": 1, "online": 1, "discovered": 0, "discoveredHidden": 0, "nodes": 4,
               "unusedNodes": 3, "totals": { … } } }
```
- `inbounds`: `proxy` always (`active` = sing-box running); `gateway` only
  when `Settings.gateway.enabled` (`listen` = resolved server IP, `error` =
  why it is not active).
- `clients`, in display order (the UI does not re-sort): devices grouped by
  `mode` (`proxy`, `both`, `gateway`), then by name (case-insensitive), then
  id; then up to 20 discovered LAN clients (`id` `discovered:<ip>`, newest
  first; the rest counted in `summary.discoveredHidden`); then `unknown`
  (named 其他设备（默认策略）: the policy for unregistered clients, not a
  device, so it is listed even when nobody uses it). Discovered/unknown appear only when
  gateway mode is enabled. `routes` groups the enabled effective rules
  (`model.EffectiveRules`) by (`layer`, `outbound`) in first-appearance
  order — `rules` = count, `first` = effective index of the first one — and
  ends with the `default` route; `[]` for a disabled device and for
  discovered clients. `live` is sorted by outbound, then `via`
  (`proxy`|`gateway`); `unknown.live` aggregates all discovered clients.
- `outbounds`: `direct` (always), then every referenced node (by `clients`
  desc, name, id; a deleted node has `missing:true` and label
  `节点 #N（已删除）`), then `block` if referenced. Unreferenced nodes are not
  listed (`summary.unusedNodes` counts the enabled ones).
- Live data: the outbound of a connection comes from its Clash `chains`
  (`direct`/`block`/`node-N`), else the rule's `=> route(tag)`. Connections
  whose outbound cannot be mapped are counted in `live.unmapped`. Rates are
  approximate: byte deltas per connection since the previous poll (0 on the
  first poll; connections closed between polls lose their last delta).
  `live.available:false` (no data, `polledAt:null`) before the first poll or
  when the Clash API is unreachable; static routing is still returned.
- `?device=<id>`: `clients` holds only that device and `outbounds` only the
  refs it touches; `summary` stays global. 400 `无效的 id`, 404 unknown device.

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
Outbounds: `direct` | `block` | `node:<id>`. Every layer's rules may carry
`backups` (v0.16, see "备用节点 / failover (v0.16)").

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
| `GET /api/devices/{id}/effective-rules` | – | `{"rules": [EffectiveRule], "defaultOutbound": OutboundRef, "backupOutbounds"?: [OutboundRef], "inheritNodeRules": bool, "inheritGlobalRules": bool}` (v0.16: `backupOutbounds` = the default's 备用节点, omitted when none) |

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

## 旁路由 / gateway mode (v0.5)

Goal: a LAN client only points its **default gateway and DNS** at the
switchyard host (by hand, or via the main router's DHCP) and is routed by
the same layered rules as proxy devices — nothing is installed on the
client. sing-box captures forwarded traffic with a `tun` inbound
(`auto_route` + `auto_redirect`, Linux only), answers DNS (`hijack-dns`) and
sniffs HTTP Host / TLS SNI so domain rules work. Proxy access (mixed inbound,
`auth_user`) keeps working unchanged in the same sing-box process.

Fixed names (Go constants in `internal/model`): inbound tag `in-tun`
(Clash API `metadata.type` = `"tun/in-tun"`), interface `sy-tun0` (install.sh
FORWARD rules match it), IPv6 tun address `fdfe:dcba:9876::1/126`, MTU 9000.

### Settings: `Settings.gateway` (`model.GatewaySettings`)

| Field | Type | Default | Meaning |
|---|---|---|---|
| `enabled` | bool | `false` | user switch. tun is compiled only if enabled **and** preflight `ok` |
| `lanInterface` | string | `""` = auto | interface of the IPv4 default route; for preflight + CIDR auto-detect only |
| `lanCidrs` | [string] | `[]` = auto | client networks for the unknown-client layer + discovery; auto = masked IPv4 prefixes of `lanInterface` |
| `unknownPolicy` | `"allow"` \| `"block"` | `"allow"` | LAN clients matching no device: `allow` = global rules then `unknownOutbound`; `block` = reject (DNS still answered) |
| `unknownOutbound` | OutboundRef | `"direct"` | fallback for unknown clients under `allow`; a node ref blocks deleting that node |
| `remoteDns` | string | `"tcp://1.1.1.1"` | resolver used **through a node** for queries whose domain is routed to that node (anti-pollution). `1.1.1.1` (= tcp), `tcp://`, `tls://`, `https://…`; `udp://` rejected |
| `tunAddress` | string | `"198.18.0.1/30"` | IPv4 prefix of `sy-tun0`, bits 24–30; not 172.19/30 because Docker uses 172.17–31 |
| `localDns` | [LocalDnsRecord] | `[]` | (v0.34) names the gateway DNS answers itself with LAN IPs for captured clients; always present in a GET; see 本地解析 below |

DNS hijack and sniffing are always on for captured traffic (not settings —
turning them off would silently break every domain rule).

The store fills zero fields per field (`model.FillGatewayDefaults`), so old
databases need no migration for settings. `GET /api/settings` returns
`gateway`; **`PUT /api/settings` ignores the `gateway` key** and keeps the
stored value (the existing settings form spreads the loaded object, which
must not clobber a concurrent gateway change).

| Method & path | Body | Response |
|---|---|---|
| `GET /api/gateway/settings` | – | `{"settings": GatewaySettings}` |
| `PUT /api/gateway/settings` | `GatewaySettings` (whole object; missing/empty fields → defaults, **except** a missing / `null` `localDns` keeps the stored records; `[]` clears them) | `{"settings", "preflight": GatewayPreflight, "apply"}` |

Validation (400 `problems`, prefix `旁路由: `): `lanInterface` "" or
`^[A-Za-z0-9_.:@-]{1,15}$`; `lanCidrs` ≤ 32 entries, each a valid prefix
(canonicalised to masked form, deduped; IPv4 bits ≥ 8, IPv6 bits ≥ 32);
`unknownPolicy` in {allow, block}; `unknownOutbound` valid and existing;
`remoteDns` parseable as above; `tunAddress` IPv4 prefix 24–30 bits, not
overlapping `lanCidrs` (configured or detected) or any device `sourceIps`;
`localDns` ≤ 200 records, each a valid exact name or `*.example.com` (≥ 2
labels, not `.local`, not an IP), 1–4 plain IPv4 addresses (no CIDR, no
unspecified / loopback / multicast / link-local, IPv6 not yet supported), a
note ≤ 200 characters without line breaks, no name twice (record problems
are reported even when `tunAddress` is invalid).
Saving `enabled:true` while preflight fails is **allowed** (200): the setting
is stored, the config is applied without tun and `apply.gateway` explains.
Apply reason: `开启旁路由` / `关闭旁路由` / `修改旁路由设置` / `修改本地解析`
(v0.34: only `localDns` changed).

Compiler-side validation (on every compile, active or not): when gateway is
**active**, any emitted node outbound containing `routing_mark` is a problem
(`节点 <name>: 旁路由模式下不能使用 routing_mark`) — it conflicts with
`auto_redirect` and `sing-box check` does not catch it. Never emit
`route.default_mark`.

### Devices

New fields (`model.Device`):

- `access`: adds `"gateway"` = 旁路由-only. Such a device is **not** a user of
  the mixed inbound; its `username` stays the unique identity / activity key
  and a password is still generated and stored (unused; the UI hides it).
  Switching it later to `socks5`/`http` makes the credentials live.
- `sourceIps: [string]` — IP or CIDR, IPv4/IPv6, ≤ 32. Canonical form via
  `model.NormalizeSourceIP` (plain address, or masked prefix; full-length
  prefix → plain address). Rejects unspecified, loopback, multicast, zones,
  IPv4 < /8, IPv6 < /32.
- `sourceMacs: [string]` — ≤ 16, `model.NormalizeMAC` → lowercase
  `aa:bb:cc:dd:ee:ff` (accepts `-`, `.` spellings; rejects zero, broadcast,
  multicast).

Always present in responses (`[]` when none). `POST /api/devices`: absent →
`[]`. `PUT /api/devices/{id}`: absent/`null` → **keep current**; present
(even `[]`) → replace. Batch actions don't touch them.

Validation (400 `problems`): `access` in {socks5, http, gateway} (message
`接入方式 %q 无效（socks5、http 或 gateway）`); `access == "gateway"` needs
≥ 1 identifier (`旁路由设备至少需要填写一个 IP 或 MAC 地址`); each entry valid;
duplicates within one device are silently deduped.

Uniqueness across **all** devices (enabled or not) → **409**:
- same MAC on another device: `MAC aa:bb:… 已被设备「<name>」使用`;
- any overlap of IP/CIDR entries (equal, or one contains the other):
  `IP 192.168.1.0/28 与设备「<name>」的 192.168.1.5 重叠`.
The store enforces exact duplicates (UNIQUE(kind,value)); the API checks
overlap before writing.

A device may have proxy access **and** identifiers (both paths routed).
Identifiers don't change explain/effective-rules: the effective list is the
same in both paths.

### Compile semantics

`compiler.Input` gains:
```go
Gateway GatewayInput
type GatewayInput struct {
    Active   bool     // api: Settings.Gateway.Enabled && preflight.OK (and not stripped after a failed start)
    LANCIDRs []string // resolved (preflight.LANCIDRs); non-empty when Active
}
```
Policy / unknown outbound / remoteDns / tunAddress come from
`Input.Settings.Gateway`. With `Active == false` the output is byte-for-byte
what v0.4 produced, except that devices with `access:"gateway"` are not
mixed users.

Proxy part (unchanged invariants): mixed inbound `in-proxy` only when at least
one **enabled device with proxy access** exists; users = those devices; the
loopback self-reject and IP-only sniff rules first; then per proxy device
(ascending id) each enabled effective rule with exactly one `auth_user`, its
fallback, then `{inbound:[in-proxy], action:reject}`.

Gateway part (only when `Active`), appended after the proxy part:

1. tun inbound:
   ```json
   {"type":"tun","tag":"in-tun","interface_name":"sy-tun0",
    "address":["<tunAddress>","fdfe:dcba:9876::1/126"],"mtu":9000,
    "auto_route":true,"auto_redirect":true,"strict_route":true,
    "exclude_uid_range":["0:4294967294"]}
   ```
   `exclude_uid_range` is mandatory: without it the host's own traffic
   (switchyard subscription fetches, apt, …) is captured via the nft output
   chain. Never set `route_exclude_address` to the LAN (breaks DNS to the
   gateway IP — sing-box already excludes connected subnets).
2. `route.auto_detect_interface: true`; `route.find_neighbor: true` only when
   any gateway device rule uses `source_mac_address`.
3. `{inbound:[in-tun], action:"sniff"}` (no ip_cidr limit).
4. `{inbound:[in-tun], protocol:["dns"], action:"hijack-dns"}`.
5. Device blocks, **pass 1: IP** — for each device (ascending id) with
   `sourceIps`: if enabled, each enabled effective rule as
   `buildRule` with `inbound:[in-tun]` + `source_ip_cidr:[all its prefixes,
   plain IPs as /32 or /128]` (no auth_user), then the fallback
   `{inbound, source_ip_cidr} → defaultOutbound`; if **disabled**, one rule
   `{inbound, source_ip_cidr, action:reject}`.
   **pass 2: MAC** — the same for devices with `sourceMacs`, matching
   `source_mac_address`. (Different item types are AND-ed inside a sing-box
   rule, so IP and MAC need separate copies; IP is primary.)
6. Unknown layer, restricted to `source_ip_cidr: LANCIDRs`:
   `allow` → every enabled global rule (+ inbound, source_ip_cidr), then
   `{inbound, source_ip_cidr: LANCIDRs} → unknownOutbound`;
   `block` → `{inbound, source_ip_cidr: LANCIDRs, action:reject}`.
7. `{inbound:[in-tun], action:route, outbound:"direct"}` — captured traffic
   from outside the LAN CIDRs (e.g. Docker containers on this host) goes
   direct, never blocked.

`block` outbound refs → `action:reject` as in proxy mode. Rule-sets
(geosite/geoip) include names used by emitted gateway/unknown rules. Nodes
referenced only by gateway rules / `unknownOutbound` are emitted even if
disabled (same as proxy references).

**DNS rules (anti-pollution, research C3).** In gateway mode the client
resolves through us and then connects to an IP; the node receives an IP, so
a polluted answer can't be fixed by routing alone. For every node `X`
referenced below, emit a DNS server
`{"type":"tcp"|"tls"|"https","tag":"dns-via-node-X","server":<remoteDns host>,
"server_port"/"path" as needed,"detour":"node-X"}` (hostname servers get
`domain_resolver:"dns-direct"`). Then `dns.rules`, in the same order as the
route blocks above (pass 1 IP, pass 2 MAC, unknown layer under `allow`):
- for each emitted rule that has a domain matcher (`domain`,
  `domainSuffix`, `domainKeyword`, `domainRegex`, `geosite` rule-sets):
  `{inbound:[in-tun], source_*, <domain matchers only>, action:"route",
  server: node X → "dns-via-node-X", direct/block → "dns-direct"}`
  (port / network / ipCidr / geoip are dropped — a wider DNS match is
  harmless; IP-only rules produce no DNS rule);
- then, if that device's (or the unknown layer's) fallback is `node:X`:
  `{inbound:[in-tun], source_*, action:"route", server:"dns-via-node-X"}`;
- disabled gateway devices: `{inbound, source_*, action:route,
  server:"dns-direct"}`.
`dns.final` stays `dns-direct`; proxy-mode DNS is untouched (socks5h
resolves remotely anyway).

Reference config (verified end to end in the research prototype; tags
follow switchyard naming — `node-3` = a node, device 7 by IP, device 8 by
MAC, one global rule `example.org → node-3`, policy allow → direct):
```json
{
  "dns": {
    "servers": [
      {"type":"udp","tag":"dns-direct","server":"223.5.5.5"},
      {"type":"tcp","tag":"dns-via-node-3","server":"1.1.1.1","detour":"node-3"}
    ],
    "rules": [
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.10/32"],"domain_suffix":["example.com"],"action":"route","server":"dns-via-node-3"},
      {"inbound":["in-tun"],"source_mac_address":["02:42:ac:1f:32:0b"],"domain_suffix":["example.com","example.org"],"action":"route","server":"dns-via-node-3"},
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.0/24"],"domain_suffix":["example.org"],"action":"route","server":"dns-via-node-3"}
    ],
    "final": "dns-direct"
  },
  "inbounds": [
    {"type":"mixed","tag":"in-proxy","listen":"0.0.0.0","listen_port":1080,"users":[{"username":"dev1","password":"…"}]},
    {"type":"tun","tag":"in-tun","interface_name":"sy-tun0","address":["198.18.0.1/30","fdfe:dcba:9876::1/126"],"mtu":9000,
     "auto_route":true,"auto_redirect":true,"strict_route":true,"exclude_uid_range":["0:4294967294"]}
  ],
  "route": {
    "auto_detect_interface": true,
    "find_neighbor": true,
    "default_domain_resolver": "dns-direct",
    "rules": [
      {"inbound":["in-proxy"],"domain":["localhost"],"domain_suffix":[".localhost"],"ip_cidr":["127.0.0.0/8","::1/128"],"action":"reject"},
      {"inbound":["in-proxy"],"ip_cidr":["0.0.0.0/0","::/0"],"action":"sniff"},
      {"auth_user":["dev1"],"domain_suffix":["example.com"],"action":"route","outbound":"node-3"},
      {"auth_user":["dev1"],"action":"route","outbound":"direct"},
      {"inbound":["in-proxy"],"action":"reject"},
      {"inbound":["in-tun"],"action":"sniff"},
      {"inbound":["in-tun"],"protocol":["dns"],"action":"hijack-dns"},
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.10/32"],"domain_suffix":["example.com"],"action":"route","outbound":"node-3"},
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.10/32"],"action":"route","outbound":"direct"},
      {"inbound":["in-tun"],"source_mac_address":["02:42:ac:1f:32:0b"],"domain_suffix":["example.com","example.org"],"action":"route","outbound":"node-3"},
      {"inbound":["in-tun"],"source_mac_address":["02:42:ac:1f:32:0b"],"action":"route","outbound":"direct"},
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.0/24"],"domain_suffix":["example.org"],"action":"route","outbound":"node-3"},
      {"inbound":["in-tun"],"source_ip_cidr":["192.168.1.0/24"],"action":"route","outbound":"direct"},
      {"inbound":["in-tun"],"action":"route","outbound":"direct"}
    ]
  }
}
```
(The research prototype's exact file: `/private/tmp/sy-v5-proto/final.json`.)

### 断网保护 / kill switch (v0.14)

`GatewaySettings.killSwitch` (boolean, default `true`; absent in stored data or in a PUT = `true`).

- While gateway mode is `enabled` and `killSwitch` is true, Switchyard keeps an nftables table `inet switchyard_guard` with one forward-hook chain (priority filter - 5): `iifname "sy-tun0" accept; oifname "sy-tun0" accept; ether daddr != { <host MACs> } accept; ip saddr { <sources> } ip daddr != { 0/8, 10/8, 100.64/10, 127/8, 169.254/16, 172.16/12, 192.168/16, 224/4, 240/4 } counter drop`.
  - sources = the resolved LAN CIDRs ∪ every registered device's IPv4 source prefixes (enabled or not); IPv6 is ignored. While the LAN cannot be detected reliably (no address yet, or no default route and no `lanInterface` / `lanCidrs` set), the networks last detected on this host are covered as well (kv `last_lan`; used for nothing else, not part of backups).
  - host MACs (re-read on every install) exempt frames that were only bridged (br_netfilter hosts), so only traffic routed by this host is dropped.
- Installed / replaced atomically (`nft -f -`) on every apply, including at boot and while gateway mode is requested but not active, and between applies by the gateway watch; removed only when gateway mode or `killSwitch` is turned off. Stopping, restarting, crashing or upgrading the service never removes it. A rollback to an older version removes it (`install.sh`), and so do `--no-gateway` and uninstall.
- Needs the `nft` command and CAP_NET_ADMIN; problems never fail the apply.
- `GET /api/status` → `gateway.killSwitch`: `{wanted, active, error, lanCidrs}` (`lanCidrs` = the protected sources; `error` is Chinese, e.g. 没有找到 nft 命令…).
- Preflight check `kill_switch` (after `nftables`): warn when 断网保护 is on and `nft` is missing. The `nftables` check notes that sing-box itself does not need the nft command.

### 只返回 IPv4 地址 / dnsIpv4Only (v0.19)

`GatewaySettings.dnsIpv4Only` (boolean, default `false`; absent in a PUT =
`false`), saved with `PUT /api/gateway/settings` like the other fields.
When on and the tun is active, the first DNS rule after the 本地解析 records
(v0.34) answers every AAAA query from the tun with an empty answer:
`{"inbound":["in-tun"],"query_type":["AAAA"],"action":"predefined","rcode":"NOERROR"}`
(sing-box 1.12+). Captured dual-stack clients then only get IPv4 addresses
and cannot reach proxied sites over native IPv6 around the gateway
(preflight `ipv6_leak` warns about such networks). It does not stop a
client that has its own IPv6 DNS from the main router.

### 本地解析 / localDns (v0.34)

`GatewaySettings.localDns`: up to 200 records

```jsonc
{"domain": "git.example.com", "ips": ["10.10.10.107"], "note": "Gitea"}
```

- `domain`: an exact name (`git.example.com`) or `*.example.com` = every
  subdomain at any depth, **not** `example.com` itself (add a second record
  for it). Stored lowercase, IDN as punycode, without the trailing dot;
  `.example.com` and `+.example.com` are accepted as `*.example.com`. At
  least two labels; `*example.com`, `a.*.b`, `*.com`, an IP and names under
  `.local` (Apple devices ask mDNS, never this DNS) are rejected.
- `ips`: 1–4 plain IPv4 addresses, canonical, deduped, in the order given.
  The field is a list of strings so IPv6 can be added later; an IPv6
  address is rejected for now, and so are addresses that are never a LAN
  host (0.0.0.0, 127/8, 169.254/16, 224/4 multicast, 240/4 with
  255.255.255.255).
- `note`: optional text, ≤ 200 characters, no line breaks.
- There is no `enabled` flag: delete a record to turn it off (an unknown
  key in a PUT is ignored).

A PUT without `localDns` (or with `null`) keeps the stored records; `[]`
clears them. The response returns the canonical list. `PUT /api/settings`
never changes them. Backups carry them; a restore takes them from the
backup even with `keepLocal=1`. An older version drops `localDns` the next
time it saves the gateway settings (downgrade).

Compiled (whenever the tun is active, and for the `in-dns-fallback`
listener while the tun cannot run): the **first** DNS rules, before
`dnsIpv4Only`, devices, rule profiles, global rules and the unknown-client
layer, scoped only by inbound (registered, disabled and unknown LAN
clients alike). Exact names come first (stored order), then wildcards with
the longest suffix first. Per record:

```json
{"inbound":["in-tun"],"domain":["git.example.com"],"query_type":["A"],"action":"predefined","rcode":"NOERROR","answer":["*. 120 IN A 10.10.10.107"]},
{"inbound":["in-tun"],"domain":["git.example.com"],"query_type":["AAAA","HTTPS","SVCB"],"action":"predefined","rcode":"NOERROR"}
```

A wildcard record matches `"domain_suffix":[".example.com"]` (leading dot =
subdomains only). The answer owner `*.` is rewritten by sing-box to the
question name (case kept), TTL 120 s. AAAA, HTTPS and SVCB get an empty
NOERROR so clients take neither the public IPv6 nor the public
`ipv4hint` / `ipv6hint`. Other query types (MX, TXT, CNAME, …) go upstream
as before. The compiler re-validates the records whenever it emits them.
For the tun config it reports problems like the PUT (apply then falls back
to the DNS fallback config); the DNS fallback config never fails on them:
a stored record that does not validate (say, from a newer version's
backup) is emitted with only its usable IPv4 addresses, or left out when
it has none or its name is not valid.

Not affected: `in-proxy` users (proxy accounts), subscription clients,
server exits, sing-box's own lookups, and devices that do not use this DNS
(Android 私人 DNS, iOS encrypted DNS profiles, browser secure DNS, IPv6 DNS
from the main router). Answers cached by clients stay until their TTL ends.

Limitation: there is **no route rule** for the record IPs. Connections to
them follow the user's rules like any other destination (a sniffed domain
rule such as `domain_suffix example.com → node` still sends the connection
to that node, and a LAN IP cannot be reached through an exit). A client in
the same subnet as the target talks to it directly and never touches the
tun. Config check `dns_gw_local_public` warns about a record IP that is
not a LAN address (RFC 1918 or 100.64.0.0/10).

### DNS mirror of direct / block rules with dropped conditions (v0.19)

A direct / block rule in the v0.8 shape whose port / port range / network
conditions cannot be known at query time is mirrored without them (an
over-approximation). Since v0.19 such a mirror is skipped when a later
node / relay / 备用节点 rule of the same source (device or 其他设备)
has a DNS mirror that may answer a common domain (equal domain, suffix
covering a domain / suffix, equal rule-set / geosite name; a keyword,
regex or inverted part counts as overlapping anything). Example:
`google.com + 端口 443 → 直连` then `google.com → 节点 3` used to answer
google.com from dns-direct (polluted, routing broken); now it resolves
through `dns-via-node-3`. The source's own fallback counts as such a later
rule when it is a node / relay / 备用节点 default (it resolves every
remaining domain through that exit): `block youtube.com network udp` with
default 节点 3 no longer answers youtube.com from dns-direct. Mirrors without
dropped conditions are unchanged.

### Apply: preflight gating and fallback

`applyLocked` when `gateway.enabled`:
1. run preflight (`GatewayPreflight`); `Active = preflight.ok`,
   `LANCIDRs = preflight.lanCidrs`. While the tun is active, a LAN address
   that is gone for a moment does not turn it off: when no check but `lan`
   fails and `lanInterface` is unchanged, the networks of the running config
   are kept;
2. compile + `rt.Apply`. If `Active` and the result is `invalid`,
   `check_failed` or `start_failed`:
   - if the previous config already had an active tun and sing-box is still
     running it (the runtime rolled back to it, or nothing was applied), it
     is **kept**: no fallback, the response is the failed attempt
     (`ok:false`) with `gateway.active:true` and
     `gateway.error: 新配置未能生效，旁路由继续运行上一版配置：<hint>` — one
     bad re-apply (e.g. after a device edit) must not take gateway routing
     and DNS away from the whole LAN;
   - otherwise (a tun start failure is fatal for the whole sing-box, so proxy
     mode would be down) record that version as is, then apply the
     **fallback** and report it.
   The fallback (also used directly when preflight fails) is the config with
   `Active=false` plus a **DNS fallback listener**: a `direct` inbound
   `in-dns-fallback` on `<serverIp>:53` with `{inbound:[in-dns-fallback],
   action:"hijack-dns"}` (→ dns.final), so LAN clients that use this host as
   DNS keep resolving (their raw traffic is forwarded by the kernel,
   unfiltered). If that config cannot start (port 53 taken, no
   CAP_NET_BIND_SERVICE) it is applied without the listener, and the
   listener is not retried for that server IP until the tun runs again or
   the gateway settings are saved.
3. `apply` gains
   `"gateway": {"requested": true, "active": false, "error": "旁路由未启用：…"}`
   (present whenever `enabled` or the previous config was active). `ok` /
   `status` describe the config actually applied (so a working proxy
   fallback is `ok:true, status:"applied"`); the UI shows a **warning
   banner** whenever `gateway.requested && !gateway.active`.
   Error text: preflight → `旁路由未启用：主机检查未通过（<failed titles>）`;
   start failure → `旁路由启动失败，已自动关闭旁路由并恢复代理模式：<hint>`;
   with the DNS fallback running, `。本机 <serverIp>:53 仍在提供 DNS，…但流量不再按规则分流（直接转发）`
   is appended
   with hints: `open /dev/net/tun: no such file` → `缺少 /dev/net/tun（容器需
   --device /dev/net/tun）`; `TUNSETIFF: operation not permitted` / `operation
   not permitted` → `缺少 CAP_NET_ADMIN 权限（用 root 运行或 install.sh
   --gateway）`; otherwise the first error line.
4. The server remembers the resulting `GatewayState` (in memory) for
   `/api/status` and activity.

With or without gateway mode, a config that is byte for byte the one the
running sing-box was started with is not applied again: no restart, `status`
is `applied` and a version is still recorded. Only `POST /api/apply` always
restarts.

Runtime (`internal/runtime`): after an **unexpected** sing-box exit while the
running config has a tun inbound, best-effort run `nft delete table inet
sing-box` if `nft` is in PATH (a kill -9 leaves the table and LAN clients are
blackholed; the automatic restart also cleans it). Never fail because of it.

### Gateway watch

Every 20 s while gateway mode is enabled (Linux only, not after sing-box was
stopped):
- not active because the preflight failed: applied once it passes (version
  reason `主机检查已通过，自动开启旁路由`). A tun that failed to start is not
  retried;
- active and the detected LAN networks changed, the same on two checks in a
  row: applied once per change (`局域网网段变化`). Networks that are only
  missing change nothing;
- 断网保护 wanted but missing or out of date (`nft` installed later, new
  prefixes or network cards): only its table is installed, sing-box is not
  touched and no version is recorded.

### Status

`GET /api/status` gains `"gateway": GatewayState`:
```json
"gateway": { "enabled": true, "active": true, "error": "", "lanInterface": "eth0",
             "lanCidrs": ["192.168.1.0/24"], "serverIp": "192.168.1.5" }
```
`lanInterface` / `lanCidrs` / `serverIp` are resolved even when disabled
(cheap detection) so the UI can show "把网关设为 192.168.1.5".

### Preflight

`GET /api/gateway/preflight` → `GatewayPreflight` (always 200, also on macOS):
```json
{ "ok": false,
  "checks": [
    {"id":"os","title":"操作系统为 Linux","status":"ok","detail":"linux/amd64","fix":""},
    {"id":"ip_forward","title":"IP 转发 (net.ipv4.ip_forward)","status":"fail","detail":"当前值 0",
     "fix":"执行：echo 'net.ipv4.ip_forward=1' | sudo tee /etc/sysctl.d/99-switchyard.conf && sudo sysctl --system\n或重新运行 install.sh --gateway"}
  ],
  "lanInterface": "eth0", "lanCidrs": ["192.168.1.0/24"], "serverIp": "192.168.1.5",
  "checkedAt": "…" }
```
Checks, in this order (`fail` makes `ok:false`; on non-Linux only `os` is
evaluated as `fail` and the rest are omitted):

| id | fail / warn when | Fix hint gist |
|---|---|---|
| `os` | fail: not Linux | 旁路由只支持 Linux 主机（Docker Desktop/macOS 不行） |
| `cap_net_admin` | fail: euid≠0 and CAP_NET_ADMIN (bit 12) not in both CapEff and CapAmb of /proc/self/status (sing-box is a child and needs ambient caps) | root 运行，或 install.sh --gateway（systemd AmbientCapabilities）；Docker `cap_add: [NET_ADMIN]` |
| `tun_device` | fail: /dev/net/tun missing or not a char device | `modprobe tun`；Docker `devices: ["/dev/net/tun:/dev/net/tun"]`；systemd `DeviceAllow=/dev/net/tun rw` |
| `ip_forward` | fail: /proc/sys/net/ipv4/ip_forward ≠ 1 | sysctl.d 99-switchyard.conf；host-network Docker must set it on the host |
| `ipv6_forward` | ok when off (not needed: v0.5 captures IPv4 only). warn only when it is on, the LAN interface has a global IPv6 and its `accept_ra` ≠ 2 (forwarding makes the kernel ignore RAs → the host's SLAAC IPv6 expires) | `sysctl -w net.ipv6.conf.all.forwarding=0`, or `net.ipv6.conf.<if>.accept_ra=2` |
| `nftables` | warn: nf_tables or nfnetlink_queue not in /sys/module (or /proc/modules) | `modprobe nf_tables nfnetlink_queue`；no `nft` binary needed |
| `forward_policy` | warn: a forward-hook base chain drops by default (policy drop/reject, or a final catch-all drop/reject rule as in firewalld) with no accept for `sy-tun0`. `iptables -S` and `nft list ruleset` are **both** read and combined (iptables-nft next to a native `inet filter` table: any dropping base chain drops); in the nft output, ip6 tables, `inet sing-box` and — when iptables works — the xtables built-in chains are skipped. warn "无法检测" when neither tool works | `iptables -I FORWARD -i sy-tun0 -j ACCEPT; iptables -I FORWARD -o sy-tun0 -j ACCEPT` (Docker hosts: DOCKER-USER chain; ufw: `ufw route allow in on sy-tun0` + out; nft: `iifname "sy-tun0" accept` / `oifname "sy-tun0" accept` in the forward chain) |
| `input_policy` | warn: an input-hook base chain drops by default (ufw "deny incoming", firewalld, nft policy drop) with no accept for DNAT'ed connections (`--ctstate DNAT` / `ct status dnat`). auto_redirect redirects captured TCP to a random local port (nat prerouting `redirect`), so it goes through INPUT, not FORWARD: TCP times out while DNS still works. Same sources as forward_policy | `iptables -I INPUT -m conntrack --ctstate DNAT -j ACCEPT`；nft `ct status dnat accept`；ufw persistence via /etc/ufw/before.rules |
| `singbox` | fail: binary unavailable or version < 1.14.0 | 安装/升级 sing-box 1.14.6 |
| `lan` | fail: no LAN interface or no IPv4 prefix and `lanCidrs` empty | 在「旁路由 → 网络」里手动填写局域网网段 |
| `ipv6_leak` | warn: LAN interface has a global IPv6 address | 主路由开着 IPv6 时客户端可能绕过旁路由；关闭客户端/主路由 IPv6，或接受泄漏 |

Preflight shells out only to `iptables`/`nft` (read-only, 3 s timeout, if
present). It runs on every apply while enabled and on each GET (no cache
required; cheap).

### Discovered clients

`GET /api/gateway/clients` →
```json
{ "active": true,
  "clients": [ { "ip": "192.168.1.37", "mac": "3c:22:fb:aa:bb:cc", "hostname": "", "vendor": "",
                 "firstSeen": "…", "lastSeen": "…", "connections": 4, "upload": 1200, "download": 88000 } ] }
```
Built by the activity poller from Clash API connections whose
`metadata.type` starts with `"tun/"`: a source belongs to a device if
`metadata.sourceIP` matches any device `sourceIps` (exact or CIDR), else if
its neighbour-table MAC matches any `sourceMacs`; otherwise, if the IP is
inside the resolved LAN CIDRs, it is a discovered client. MAC from
`/proc/net/arp` (or `ip -j neigh`), hostname only from a local DHCP lease
file if one exists (`/var/lib/misc/dnsmasq.leases`, `/tmp/dhcp.leases`;
format `expiry mac ip hostname clientid`), else `""` — sing-box exposes
neither MAC nor hostname in the Clash API. Kept in memory for 24 h after
`lastSeen`, at most 256 entries (oldest evicted), sorted by `lastSeen` desc.
`connections`/`upload`/`download` = currently open connections. Clients that
become a device disappear on the next poll. `active:false` and `[]` when
gateway is not active.

`DELETE /api/gateway/clients/{ip}` → `200 {}` — forget one entry (it
reappears if seen again). 404 if unknown.

"一键添加为设备" is a plain `POST /api/devices` with
`{"name", "access":"gateway", "sourceIps":[ip], "sourceMacs":[mac]?, "defaultOutbound"}`
(MAC optional; IP is the primary identifier — the UI recommends a DHCP
reservation on the main router).

### Activity

`GET /api/devices/activity` is still keyed by username and now also counts
captured connections, attributed as in discovery (IP first, then MAC; first
device in ascending id order — the same order the compiler emits). Do **not**
parse `source_*` out of the rule string. New fields per device:
`proxyConnections`, `gatewayConnections` (sum = `connections`),
`sourceIp` (last captured source IP, `""` if none), `gatewayLastSeen`
(null = never). Top level gains `"gatewayActive": bool`. The `available`
heuristic must ignore `tun/` connections (unknown LAN clients are not
"unattributed proxy traffic"). Proxy attribution (`auth_user=<name>`) is
unchanged.
v0.16: `upRate` / `downRate` add both paths (proxy + captured).

### Device check for gateway devices

`POST /api/devices/{id}/check` for a device with `access:"gateway"` does no
probe (the server cannot originate traffic as the client). Response adds
`mode` (`"proxy"` | `"gateway"`); for gateway devices:
```json
{ "ok": true, "mode": "gateway", "exitIp": "", "location": "", "colo": "", "latencyMs": 0,
  "target": "www.cloudflare.com", "outbound": "node:3", "reason": "无规则命中，使用默认出口",
  "layer": "default", "layerIndex": -1, "note": "", "source": {},
  "lastSeen": "…", "sourceIp": "192.168.1.37", "connections": 3, "error": "", "checkedAt": "…" }
```
`ok` = gateway active, device enabled and captured traffic seen within the
last 5 minutes. Otherwise `ok:false` and `error` is one of
`旁路由模式未开启`, `旁路由未生效：<GatewayState.error>`,
`最近 5 分钟没有收到这台设备的流量：请确认它的网关和 DNS 都设为 <serverIp>`.
404/409 (disabled)/503 (sing-box not running) as before. Persisted to
`lastCheck` with `mode:"gateway"`. Devices with `socks5`/`http` access keep
the real probe (`mode:"proxy"`), even if they also have identifiers.
Batch `check` uses the same per-device behaviour.

### Migration (user_version 4)

```sql
CREATE TABLE device_sources (
  id        INTEGER PRIMARY KEY AUTOINCREMENT,
  device_id INTEGER NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
  kind      TEXT    NOT NULL CHECK (kind IN ('ip','mac')),
  value     TEXT    NOT NULL,
  position  INTEGER NOT NULL,
  UNIQUE (kind, value)
);
CREATE INDEX device_sources_device ON device_sources(device_id, position);
```
Existing devices get no identifiers; `access` values are untouched.
Settings need no migration (JSON blob, per-field defaults on read).

### Ops

- `install.sh --gateway`: writes `/etc/sysctl.d/99-switchyard.conf`
  (`net.ipv4.ip_forward=1` only — IPv6 forwarding is not needed and would
  disable RA/SLAAC on the host) + `sysctl
  --system`; systemd unit gets
  `AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE`,
  `CapabilityBoundingSet=` the same, `DeviceAllow=/dev/net/tun rw`, no
  `PrivateDevices=yes`; adds FORWARD ACCEPT rules for `sy-tun0` (DOCKER-USER
  on Docker hosts) and an INPUT `-m conntrack --ctstate DNAT -j ACCEPT`
  (auto_redirect's redirected TCP), plus `comment "switchyard"` accept
  rules in every native nft forward / input base chain with policy drop
  (not only when iptables is missing); re-added by the unit's ExecStartPre; `modprobe tun`; prints next steps (open UI → 旁路由 → 开启;
  set client/router DHCP gateway + DNS to the server IP).
- `docker-compose.yml`: documented gateway variant —
  `network_mode: host`, `cap_add: [NET_ADMIN]`,
  `devices: ["/dev/net/tun:/dev/net/tun"]`; ip_forward must be set on the
  host. Docker Desktop (macOS/Windows) cannot do this.
- README 旁路由 section: single device vs whole LAN (main-router DHCP
  gateway + DNS), common routers, DHCP reservation advice, IPv6 caveat, and
  rollback (set the client / DHCP gateway back to the main router; turning
  the switch off removes the tun).

## 中转机 / relays (v0.7)

A **relay** (中转机) is a Linux VPS the user owns. Switchyard logs in over
SSH and deploys sing-box on it as a shadowsocks-2022 server
(`2022-blake3-aes-128-gcm`, one random 16-byte key). Nodes that are only
reachable from the relay (e.g. a socks5 proxy that only accepts the VPS's
IP, or a name only the VPS can resolve) can then go **through** it:
Switchyard → relay → node → internet. A relay can also be used directly as an
exit (`relay:<id>`): traffic then leaves from the relay's IP.

Requirements on the relay: Linux with systemd, x86_64 or arm64, root or a
sudo user, `sha256sum tar gzip useradd systemctl` present, ≥200 MB free on
`/opt`. The cloud provider's security group must allow **TCP and UDP** on the
relay's listen port (Switchyard opens ufw / firewalld itself but cannot touch
cloud security groups).

### Compile semantics

- A node with `relayId: R` is compiled with `"detour":"relay-R"` (keys sorted
  as for every node). A detoured node **never** has `domain_resolver`: its
  server name is resolved **at the relay** (fixes home DNS poisoning and
  relay-only names). The relay's own server name is resolved through
  `route.default_domain_resolver` (`dns-direct`) like any dialer.
- Relay outbound (exact keys, in this order), after all nodes, by id:
  `{"type":"shadowsocks","tag":"relay-3","server":"<serverAddress or host>","server_port":<listenPort>,"method":"2022-blake3-aes-128-gcm","password":"<key>"}`.
  With no relays the output is byte-identical to v0.6.
- **No silent leaks.** A relay outbound is emitted when the relay is enabled
  OR referenced (the `relayId` of an emitted node, or a `relay:N` ref in an
  emitted route, `ruleSetDetour` or `gateway.unknownOutbound`). Relay
  `enabled` / `status` never change how a chained node compiles: if the relay
  is down, its nodes' connections fail — they never go direct. The only way
  to stop using a relay is to clear the node's `relayId` (node editor, batch
  `clearRelay`, or `DELETE /api/relays/{id}?detach=1`). `enabled:false` only
  means: not emitted when unreferenced, skipped by the health check, greyed
  out in pickers.
- `relay:N` is a valid OutboundRef everywhere a node ref is (device default,
  rules in every layer, `ruleSetDetour`, `gateway.unknownOutbound`); tag
  `relay-N`. Validation: `出口引用的中转机 #N 不存在`; a node whose relay is
  missing: `节点 X: 经由的中转机 #N 不存在`; a bad relay record: `中转机 X: 地址 … 无效`,
  `… 端口 … 无效`, `… 密钥无效`.
- Gateway mode: a `relay:N` route gets DNS server `dns-via-relay-N`
  (`detour: relay-N`, same `remoteDns`) and DNS rules mirror it exactly as for
  `dns-via-node-N` (which keeps `detour: node-N`, itself chained).
- Activity / topology: a chained node's live flows stay attributed to
  `node:N` (the first `node-N` element of a connection's chain wins, then
  `relay-N`).
- Explain responses gain `"relayId": R` (the relay of the chosen node, or N
  for `relay:N`; omitted when 0). Latency results gain `relayId` — a node's
  delay test goes through its relay automatically.

### Settings

- `latencyTestUrl` must be `https://…` (400 `设置: 测速地址必须是 https:// 开头（sing-box 会忽略 http:// 测速地址）`):
  sing-box 1.14 silently ignores `http://` delay URLs and tests
  `https://www.gstatic.com/generate_204` instead.
- `githubMirror` (new, default `""`): prefix for GitHub downloads of the relay
  binary, e.g. `https://ghfast.top/`; `""` or an https URL ending with `/`
  (400 `设置: GitHub 加速前缀必须是以 / 结尾的 https 地址，例如 https://ghfast.top/`).

### Security

- The SSH password, private key, key passphrase, sudo password and the relay
  key are **write-only**: never returned, logged, put in argv or in job logs
  (every job string is redacted; PEM private-key blocks too).
- SSH credentials are **not stored** unless `saveCredentials: true`; then they
  are stored AES-256-GCM-encrypted with the key in `<data>/relay-secret.key`
  (0600). Without them every deploy / uninstall asks again
  (`credentials_required`).
- The relay key is stored (sing-box needs it, like device passwords); on the
  relay it is in `/etc/switchyard-relay/config.json` (0640 root:sy-relay) and
  travels only over SSH stdin. `GET /api/config/current` and
  `GET /api/config/versions/{id}` replace it with `"***"`.
- Host keys: trust on first use. The probe returns the SHA256 fingerprint; it
  is stored on create; a later mismatch is a hard error
  (`host_key_mismatch`) — re-trust with `probe {retrust:true}` + `PUT
  hostKeyFingerprint`.
- Remote commands interpolate only validated values (ports, the pinned
  version / sha, arch, constant paths); user strings (mirror URL, config)
  go over stdin.

### Relay JSON

```json
{"id":3,"name":"东京中转","host":"203.0.113.7","sshPort":22,"sshUser":"root",
 "authType":"password","hasCredentials":false,
 "hostKeyFingerprint":"SHA256:u7DfrG+TZb+ybViq/rfJyOtefojSdfUB+XOujwEk9SQ",
 "serverAddress":"","protocol":"ss2022","method":"2022-blake3-aes-128-gcm",
 "listenPort":34127,"hasKey":true,"status":"ready","statusMessage":"",
 "arch":"amd64","os":"Debian GNU/Linux 12 (bookworm)","singBoxVersion":"1.14.6",
 "upgradeAvailable":false,"deployedAt":"2026-11-28T09:00:00Z",
 "lastCheckAt":"2026-11-28T09:05:00Z","lastDelayMs":182,"enabled":true,
 "nodeCount":4,"activeJobId":null,"createdAt":"…","updatedAt":"…"}
```

`status`: `new` (nothing deployed / uninstalled) · `deploying` (a deploy or
uninstall job runs) · `ready` · `failed` (last deploy failed) · `unreachable`
(deployed, TCP to `serverAddress||host:listenPort` failed at the last check).
`upgradeAvailable` = deployed version ≠ the pinned one; `nodeCount` = nodes
with this `relayId`; `activeJobId` = running job or null. `serverAddress`
("" = host) is the address the panel dials for the relay inbound.

Credentials object (request only): `{"password","privateKey","passphrase","sudoPassword"}`, all optional.
For `authType:"password"` the password is also used for sudo unless
`sudoPassword` is set. When a request carries `credentials` but no
`authType` (probe with `relayId`, deploy, uninstall, PUT with
`saveCredentials:true`), the login method follows the credentials: a
`privateKey` alone means key auth, a `password` alone password auth; PUT then
stores that method with the credentials. Saved credentials are dropped when
host, SSH port, user or method change; the trusted fingerprint only when host
or SSH port change (or the same request sends a new one).

### Endpoints

| Method & path | Body | Response |
|---|---|---|
| `POST /api/relays/probe` | `{relayId?, host, sshPort, sshUser, authType, credentials?, hostKeyFingerprint?, listenPort?, retrust?}` | 200 `{ok:true, fingerprint, trusted, system, blockers, warnings}` or 200 `{ok:false, code, error, hint, fingerprint[, expectedFingerprint]}`; 400 validation / `credentials_required` |
| `POST /api/relays` | `{name?, host, sshPort?, sshUser?, authType?, hostKeyFingerprint, serverAddress?, listenPort? (0 = random 20000-60000), enabled?, saveCredentials?, credentials?}` | `{relay, apply}`; 400 (incl. `请先完成连接检查并确认主机指纹`); 409 name |
| `GET /api/relays` | – | `{relays:[Relay]}` |
| `GET /api/relays/{id}` | – | `{relay}`; 404 `未找到：中转机 N` |
| `PUT /api/relays/{id}` | any of `name, host, sshPort, sshUser, authType, serverAddress, enabled, hostKeyFingerprint, saveCredentials, credentials` (absent = keep) | `{relay, apply}`; `saveCredentials:false` deletes stored creds; `listenPort` → 400 `端口只能在重新部署时修改`; 409 `relay_busy` |
| `DELETE /api/relays/{id}[?detach=1]` | – | `{apply, detached:[nodeIds]}`; 409 `relay_in_use` (+`nodes:[{id,name}]`), `relay_referenced` (detach does not help), `relay_busy` (+`jobId`) |
| `POST /api/relays/{id}/deploy` | `{credentials?, listenPort? (absent = keep, 0 = new random), binarySource?: auto\|local\|remote, saveCredentials?}` | 202 `{job}`; 400 `credentials_required`; 409 `relay_busy`, `untrusted` |
| `POST /api/relays/{id}/uninstall` | `{credentials?, removeRecord?, detach?, saveCredentials?}` | 202 `{job}`; with `removeRecord` the 409s of DELETE are returned up front |
| `POST /api/relays/{id}/test` | – | `{relay, tcp:{ok,error}, delay:{ok,latencyMs,error}}` — records the check; status flips ready ↔ unreachable only |
| `POST /api/relays/{id}/suggest` | `{nodeIds?}` (default all enabled — those already on this relay first — capped at 200 with `result.truncated`; an explicit list over 200 is a 400) | 202 `{job}`; 409 `not_deployed`; 503 `sing-box 不可用` |
| `GET /api/relays/jobs/{jobId}` | – | `{job}`; 404 `任务不存在或已过期` |
| `POST /api/relays/jobs/{jobId}/cancel` | – | `{job}` (no-op when finished) |
| `GET /api/relays/binaries` | – | `{version, mirror, items:[{arch, cached, size, sha256 (pin)}]}` |
| `POST /api/relays/binaries/{arch}` | raw `.tar.gz`, `Content-Type: application/gzip` (or `application/x-gzip`, `application/octet-stream`), ≤64 MiB | `{item}`; 400 `文件校验失败：不是官方 sing-box 1.14.6 linux-amd64 安装包` / `架构只能是 amd64 或 arm64`; 413 `文件过大` |

`deploy` changes the listen port only when the request asks (`listenPort`),
and it is stored only after the remote deploy succeeded, so the compiled port
always matches the deployed one. For a relay never deployed whose port is in
use by another program, a random free port is picked (≤5 tries) and reported
in the `system` step; an explicitly requested busy port fails with
`port_busy`. Redeploy is idempotent (same key, same config); the key never
rotates in v0.7.

Changes to existing endpoints: Node JSON gains `relayId` (number or null);
`POST /api/nodes` / `PUT /api/nodes/{id}` take `relayId` (absent = keep,
create: none; `null`/`0` = clear; `N` = set, 400 `中转机 #N 不存在`);
`POST /api/nodes/import` takes `relayId` (404 `未找到：中转机 N`);
`POST /api/nodes/batch` adds `{"action":"setRelay","relayId":N}` and
`{"action":"clearRelay"}` (normal BatchResponse, one apply);
`GET /api/status` counts gain `relays`, `relaysReady`.

`GET /api/topology`: `outbounds[]` kind adds `"relay"` (a `relay:N` exit;
`relayId`, label = relay name, `latencyMs` = `lastDelayMs`); node entries
gain `relayId` (number or null). New top-level `relays:[{id, ref, name, host,
status, enabled, nodeIds, asOutbound, latencyMs, totals}]` — every relay with
a chained node among the outbounds or used as an outbound; `totals` = its
chained nodes' totals + its own. `summary.relays` = its length.

### Jobs

Long operations are in-memory jobs (one running job per relay; finished jobs
kept 1 hour, at most 100), polled by the UI.

```json
{"id":"j6f1c0a9b2d3e4f50","relayId":3,"kind":"deploy","status":"running","current":"binary",
 "code":"","error":"","hint":"",
 "steps":[{"id":"connect","title":"连接","status":"done","message":"已登录 root@203.0.113.7:22","log":"","progress":null,"startedAt":"…","endedAt":"…","durationMs":412}, …],
 "startedAt":"…","finishedAt":null,"result":null,"applyResult":null}
```

- `status`: running · succeeded · failed · canceled. Step status: pending ·
  running · done · warn · failed · skipped; `log` is redacted, last 4 KiB;
  `progress` `{done,total}` (bytes for `binary`, nodes for suggest `test`).
- Deploy steps: `connect` 连接 · `system` 检查系统 · `binary` 准备 sing-box ·
  `upload` 上传 · `config` 写入配置 · `service` 启动服务 · `firewall` 放行防火墙 ·
  `verify` 连通性测试. Uninstall: `connect` · `stop` 停止服务 · `firewall`
  移除防火墙规则 · `cleanup` 删除文件. Suggest: `prepare` 准备检测 · `test` 测速 ·
  `finish` 汇总.
- `binarySource` auto: the panel's cache `<data>/relay-bin/` if verified, else
  download (`githubMirror` + GitHub URL; 60 s stall / 10 min total), else the
  relay downloads it itself (curl/wget); local: panel only; remote: relay
  only. Every path is sha256-checked against the pins (locally and with
  `sha256sum -c` on the relay).
- `verify`: (a) TCP from the panel to the relay port (5 s) — failure ends
  the job with `unreachable_port` (relay status `unreachable`, the deploy is
  still recorded); (b) apply + Clash delay test through `relay-N` (8 s) —
  failure is a `warn` (the relay may have no internet, or its clock is off),
  status `ready`; skipped when sing-box is not running.
- Deploy `result`: `{listenPort, singBoxVersion, arch, os, tcpOk, delayMs}`
  (delayMs -1 = failed); `applyResult` is the ApplyResult of the verify
  apply — deliberately not `apply`, so polling never fires the global apply
  banner. Suggest `result`: `{relayId, testUrl, items:[{nodeId, name,
  protocol, currentRelayId, direct:{ok,latencyMs,error}, viaRelay:{…},
  recommend: relay|direct|either|unreachable, faster: direct|relay|"", udp}],
  total, truncated?}` (`total` = candidate nodes; `truncated` when only the
  first 200 of the default selection were tested)
  (`udp:false` for http nodes). The suggest job runs a throw-away sing-box
  (`compiler.ProbeConfig`, same binary, own loopback Clash API) and never
  touches the running config.

Error codes (`code` of probe bodies, job `code`): `ssh_timeout`,
`ssh_refused`, `ssh_dns`, `ssh_auth`, `ssh_via` (v0.27: the server in between, `sshViaId`, cannot be used), `key_invalid`, `key_encrypted`,
`key_passphrase`, `host_key_mismatch`, `no_root`, `sudo_password`,
`sudo_wrong`, `requiretty`, `no_systemd`, `unsupported_arch`,
`unsupported_os`, `missing_tools`, `disk_full`, `port_busy`,
`download_failed`, `checksum_mismatch`, `config_check_failed`,
`service_failed`, `unreachable_port`, `canceled`, `internal`; plus the HTTP
codes `credentials_required`, `untrusted`, `relay_busy`, `relay_in_use`,
`relay_referenced`, `not_deployed`. Probe warnings: `clock_skew` (>30 s;
ss2022 needs the clocks within 30 s), `other_owner`, `port_busy`,
`firewall_iptables`, `no_ss`, `no_downloader`.

### Remote layout

| What | Where |
|---|---|
| binary | `/opt/switchyard-relay/sing-box-<ver>/sing-box`, symlink `/opt/switchyard-relay/current` (current + one previous version kept) |
| config | `/etc/switchyard-relay/config.json` (0640 root:sy-relay; dir 0750) — shadowsocks inbound on `::` (or `0.0.0.0` without IPv6), `route.final: direct` |
| markers | `/etc/switchyard-relay/installed.sha256`, `/etc/switchyard-relay/owner` (`<instanceId>:<relayId>`) |
| state | `/var/lib/switchyard-relay` |
| service | `/etc/systemd/system/switchyard-relay.service`, user `sy-relay` (system user, nologin), `NoNewPrivileges`, `ProtectSystem=strict`, no capabilities, `Restart=always` |
| firewall | ufw `allow P/tcp`, `P/udp` (comment switchyard-relay) or firewalld `--add-port`, only for rules not already present; the rules actually added are recorded in `/etc/switchyard-relay/firewall`, and only those are removed on uninstall / port change (pre-existing rules for the same port are never touched) |

Uninstall removes all of it (unit, files, user, firewall rules); nodes that
go through the relay stop working until their `relayId` is cleared — they
never fall back to direct.

The panel checks every enabled, deployed relay every 5 minutes (TCP + delay
when sing-box runs) and flips `ready` ↔ `unreachable`; relays left
`deploying` by a panel restart become `failed`
(`部署被中断（面板重启），请重新部署`).

The sing-box version and sha256 pins live in `internal/relay/pins.go`; a
test asserts they equal the Makefile's `SING_BOX_VERSION` /
`SING_BOX_SHA256_<arch>` and install.sh. `scripts/e2e-relay.sh` exercises the
whole flow in Docker.

### Migration (user_version 5)

```sql
CREATE TABLE relays (
  id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL UNIQUE, host TEXT NOT NULL,
  ssh_port INTEGER NOT NULL DEFAULT 22, ssh_user TEXT NOT NULL DEFAULT 'root',
  auth_type TEXT NOT NULL DEFAULT 'password', credentials BLOB, host_key_fp TEXT NOT NULL DEFAULT '',
  server_address TEXT NOT NULL DEFAULT '', protocol TEXT NOT NULL DEFAULT 'ss2022',
  method TEXT NOT NULL DEFAULT '2022-blake3-aes-128-gcm', listen_port INTEGER NOT NULL, psk TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'new', status_message TEXT NOT NULL DEFAULT '', arch TEXT NOT NULL DEFAULT '',
  os TEXT NOT NULL DEFAULT '', singbox_version TEXT NOT NULL DEFAULT '', deployed_at TEXT, last_check_at TEXT,
  last_delay_ms INTEGER, enabled INTEGER NOT NULL DEFAULT 1, created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
ALTER TABLE nodes ADD COLUMN relay_id INTEGER REFERENCES relays(id);
CREATE INDEX nodes_relay ON nodes(relay_id);
```
Existing nodes get `relay_id NULL` (direct). Settings need no migration
(`githubMirror` defaults to ""); an existing `http://` latency URL keeps
working until settings are saved, when it must be changed to https.

### v0.9 additions (additive)

A relays row is now a 「我的服务器」 record (see "我的服务器 / servers
(v0.9)"): every `/api/relays/*` route is an alias of `/api/servers/*` on the
same handler and returns a superset (`roleRelay`, `inbounds`, `viaRelayId`,
`viaRelayName`, `firewallAuto`, `exitAllowPrivate`, `exitDns`, `pendingDeploy`,
`securityGroupPorts`, `generatedNodeCount`; create/PUT/test also return the
object under `server`). Existing relays migrate as `roleRelay:true` with no
inbounds and compile exactly as before. Deploy jobs have two more steps,
`material` and `nodes`, which are `skipped` for relay-only records
(`scripts/e2e-relay.sh` asserts steps by id and is unchanged). A relay-only
deploy records `deployedHash` lazily. Creating a second record with the same
`host` + `sshPort` is refused (409 `server_exists`). `relay:N` and
`node.relayId=N` must point at a record with the relay role (「服务器 X 没有开启中转功能」).

## Rules v0.9 (conditions, logical, drop, rule sets)

Every rule layer (device, node, global — and the inline rules of a user
rule set) shares one `match` shape. All new keys are optional and additive:
rules stored before v0.9 decode, validate and compile exactly as before
(configs without rule sets are byte-identical to v0.8). **No migration.**

### `match` fields

| key | type | sing-box | notes |
|---|---|---|---|
| `domain` / `domainSuffix` / `domainKeyword` / `domainRegex` | string[] | `domain` / `domain_suffix` / `domain_keyword` / `domain_regex` | unchanged (lowercased on emit) |
| `geosite` / `geoip` | string[] | `rule_set` `geosite-<x>` / `geoip-<x>` | unchanged |
| `ruleSet` | string[] | `rule_set` `user-<name>` and / or `user-<name>.ip` (after the geo tags; see User rule sets) | names of `settings.ruleSets`; must exist |
| `ipCidr` | string[] | `ip_cidr` | unchanged |
| `ipIsPrivate` | bool | `ip_is_private` | destination is private / LAN (sing-box `!IsPublicAddr`) |
| `sourceIpCidr` | string[] | `source_ip_cidr` | prefix or bare IP |
| `sourceIpIsPrivate` | bool | `source_ip_is_private` | |
| `port` / `portRange` | int[] / string[] | `port` / `port_range` | unchanged |
| `sourcePort` / `sourcePortRange` | int[] / string[] | `source_port` / `source_port_range` | same syntax as port / portRange |
| `network` | "" \| tcp \| udp \| icmp | `network` | `icmp` only matches 旁路由 (tun) traffic: refused in device rules of a device without gateway identifiers (「ICMP（ping）只在旁路由模式下能分流」), allowed in node / global rules |
| `ipVersion` | 0 \| 4 \| 6 | `ip_version` | |
| `protocol` | string[] | `protocol` (sniffed) | tls http quic dns stun bittorrent dtls ssh rdp ntp |
| `client` | string[] | `client` (sniffed) | chromium safari firefox quic-go (QUIC only) |
| `invert` | bool | `invert` | the rule matches when its conditions do NOT hold |
| `logical` | `{mode:"and"\|"or", rules:[match…]}` | `{"type":"logical","mode","rules":[…]}` | see below |

Matching inside one (non-logical) match is sing-box's: (domain* ‖ ipCidr ‖
ipIsPrivate ‖ geosite/geoip) && (port ‖ portRange) && (sourceIpCidr ‖
sourceIpIsPrivate) && (sourcePort ‖ sourcePortRange) && every other field.
A `ruleSet` cannot share a match with destination fields (domain*, ipCidr,
ipIsPrivate, geosite, geoip): 「规则集请单独写一条规则，或放进「组合条件」里」.

**Logical.** When `logical` is set only `invert` may be set next to it
(「使用了组合条件时，其他条件要放进组合里」); `mode` is `and`/`or`; 1–16 non-empty
children; nesting depth ≤ 3 (the root logical counts as 1); ≤ 64 leaf
conditions per rule in total.

**Strict decoding.** `match` objects (at any depth, and the inline rules of
`settings.ruleSets`) are decoded strictly: an unknown key is a 400
`不认识的匹配条件 "x"`. Client-only sing-box conditions (`process*`,
`package*`, `user`, `userId`/`user_id`, `wifi*`, `networkType`,
`networkIsExpensive`, `networkIsConstrained`, `clashMode`, `preferredBy`,
`sourceMac*`, `sourceHostname`, any spelling) get the 400 message
「进程名、应用包名、系统用户、WiFi、网络类型等条件只有在设备本机运行 sing-box 时才能判断，Switchyard 在路由器/服务器上统一分流，看不到这些信息，因此不支持」.
The rest of the request bodies stay lenient.

### Outbound `drop`

`"drop"` is a new outbound ref, valid wherever `block` is (rule outbound,
`defaultOutbound`, `gateway.unknownOutbound`): compiled as
`{"action":"reject","method":"drop"}` — packets are silently dropped and the
client waits for its own timeout. Invalid as `ruleSetDetour` or a rule set
`detour`. Activity / topology / check treat it like `block` (sing-box logs
`=> reject(drop)`).

### Compiled config

- **Scoping.** A plain match gets the device scope merged in (`auth_user`,
  or `inbound` + `source_ip_cidr`/`source_mac_address` on the tun, or the
  LAN CIDRs for the unknown-client layer) exactly as before. A match with
  `invert`, `logical` or any `source*` condition is emitted as
  `{"type":"logical","mode":"and","rules":[<scope>, <match>],…action}` so
  the scope is never inverted or OR-ed. Sing-box prints it as
  `auth_user=u && …`, so per-device attribution is unchanged.
- **Sniff.** The proxy inbound still sniffs only IP destinations up front. A
  device whose effective rules use `protocol` / `client` gets one
  `{"inbound":["in-proxy"],"auth_user":[u],"action":"sniff"}` right before
  its first such rule. Note: sniffing replaces the matched domain by the
  sniffed TLS SNI / HTTP Host for the rest of that connection, so it is
  never added for devices that do not use these conditions, and rules
  before that point always match the requested name. Sniffing can add up
  to 300 ms to new connections of server-speaks-first protocols. The tun
  (旁路由) inbound already sniffs everything.
- **Rule-set downloads (http_clients).** The deprecated
  `download_detour` is gone. When at least one rule set (geo or user) is
  emitted as `type: remote` (only one without a local copy, see User rule
  sets), the config gets top-level
  `"http_clients":[{"tag":"dl-direct"},{"tag":"dl-node-3","detour":"node-3"},…]`
  (sorted; the direct client never has a detour — a detour to a plain direct
  outbound is fatal), each remote set gets `"http_client":"dl-<outbound tag>"`
  and `route.default_http_client` is the `ruleSetDetour` client.
- **Gateway DNS mirroring** (resolve a rule's domains through its node).
  Plain rules keep the v0.8 shape (scope merged in; port / network
  dropped). Inverted, logical, `source*` and `ruleSet` rules are mirrored as
  `{"type":"logical","mode":"and","rules":[{device scope},{match}]}`.
  Conditions unknown at query time (destination IP, ports, network,
  `protocol`/`client`, `ipVersion`) are approximated: over-approximated for
  node / relay outbounds (every domain the rule may send there resolves
  through it), under-approximated for direct / block rules that use a v0.9
  condition (so e.g. "google.com + QUIC → block" cannot shadow a later
  "google.com → node" mirror). Rules with nothing domain-shaped left produce
  no DNS rule. Of a user rule set only the domain half is referenced; a set
  with IP ranges only counts as a destination IP condition, like geoip. An
  inline set with inverted or logical rules on domains **and** destination IPs
  has a third set `user-<name>.dns` (the domain half plus the over-approximated
  domain part of those rules), emitted only when a DNS rule that
  over-approximates uses it.

### User rule sets: `settings.ruleSets`

```json
"ruleSets": [
  {"name":"ads","label":"我的广告","kind":"remote","url":"https://…/ads.srs",
   "format":"","detour":"","updateInterval":"1d","note":""},
  {"name":"work","kind":"inline","rules":[{"domainSuffix":["corp.example"]},{"ipCidr":["10.8.0.0/16"]}]}
]
```

- `name` `^[a-z0-9][a-z0-9_-]{0,31}$`, unique; compiled tag `user-<name>`.
  IP ranges are split off into a second set `user-<name>.ip`: route rules use
  both, DNS rules only the first (with an IP range in a DNS rule sing-box asks
  that rule's DNS server for every domain that gets there). An inline set has
  only the halves it needs, a downloaded one always both. An inverted or
  logical rule with destination IPs goes whole into the IP half.
  `label` ≤ 64 runes. At most 128 sets (64 before v0.11).
- `kind:"remote"`: `url` http(s) ≤ 2048 chars, no `rules`; `format`
  `binary`|`source`|"" (by extension: `.json` = source, else binary);
  `detour` "" = `ruleSetDetour`, otherwise any ref except block/drop (counts as
  a reference for node / relay delete); `updateInterval` "" = `1d`, else
  `^[1-9][0-9]{0,3}[mhd]$`.
- `kind:"inline"`: 1–256 `rules` in the headless subset — `domain*`,
  `ipCidr`, `sourceIpCidr`, `port`, `portRange`, `sourcePort`,
  `sourcePortRange`, `network` (tcp|udp), `invert`, `logical`. Not allowed:
  `ipIsPrivate`, `ruleSet`, `geosite`, `geoip`, `protocol`, `client`,
  `sourceIpIsPrivate`, `ipVersion`.
- Only sets referenced by an emitted rule are compiled (sorted by tag, after
  the geo sets).
- **Local copies.** Remote sets, and geosite / geoip lists that are not
  bundled, are downloaded by Switchyard to `<data>/rulesets` and compiled as
  `type: local`, `format: binary` (`.srs`; a user set as its two halves, an
  AdGuard `.srs` whole as the domain half). Next to them a small `.json` holds
  the checksums: a missing, empty or damaged file counts as no copy and is
  downloaded again.
- **Download exit.** The set's `detour`, else `ruleSetDetour`. For a node or
  relay a short-lived second sing-box with only that outbound (and a loopback
  proxy with random credentials) carries the download, one for all sets of the
  same exit; there is no direct request. For a GitHub address `githubMirror`
  is tried as well, through the same exit, when the address itself fails or
  takes more than 4 s.
- An apply waits up to 10 s for a new download, with sing-box still running; a
  slower one goes on in the background and later applies do not wait for it
  again. It ends after 5 min, or after 30 s without data; at once when an apply
  no longer needs the set or gets it from another address, mirror or exit
  (previews and checks never end one). Up to 6 downloads run at a time; what
  they bring is converted one set after the other, because sing-box needs
  several hundred MB for a large list. Copies are refreshed at `updateInterval` (geosite / geoip:
  daily) without a restart; a failed refresh keeps the old copy.
- **A set that is still missing never stops a running sing-box.** The apply
  ends with `start_failed` and `held: true`, its `error` names the set, its
  address and the reason; the change is saved, the previous config keeps
  running. The download is tried again about every 10 min, and at once by
  `POST /api/apply` (one that is still running goes on) or after a change of
  the address, `githubMirror` or the exit. When it is through, the saved state
  is applied by itself (version reason `规则集已下载到本机`). Until then every
  other change waits for it too, without delay.
- Sets that `config.json` already has as `type: remote` (from an older version)
  are in sing-box's cache and hold nothing up. Their copies are used by the
  next apply, or at once when that changes the DNS rules of the active gateway.
- At boot the previous `config.json` is started while a missing set is
  downloaded. Only when nothing runs (no previous config, or it does not start)
  sing-box is started with the set as `type: remote` (a user set undivided, as
  `user-<name>`) and downloads it through its exit. A config with rule-set
  files or remote sets gets 20 s instead of 3 s to become ready.
- `GET /api/settings` returns `ruleSets` (absent when empty).
  `PUT /api/settings`: absent / `null` `ruleSets` keeps the stored list (old
  clients never wipe it); a present list replaces it. Removing a set that
  any rule (any layer, any depth, enabled or not) still references is a
  **409** `{"code":"rule_set_in_use","error":"规则集 我的 正在被 设备 pc 的规则 #2、全局规则 #1 使用","ruleSet":"x","refs":[…]}`.

### Explain (rule tester)

Evaluation is three-valued (Kleene): `not unknown = unknown`, `and = min`,
`or = max`. Decidable offline: `ipIsPrivate` / `ipVersion` on an IP
target, `network` (tcp assumed), inline rule sets (expanded), and source IP
conditions of a gateway-only device identified by exactly one address.
`ipIsPrivate` on a domain target never matches (no DNS on the server; same
note as ipCidr). Undecidable rules are listed in `uncertain` /
`uncertainEffective` and the reason gets one note per category: geosite/geoip,
domain condition on an IP target (sniff), 「取决于是哪台设备/哪个端口发起的连接」
(source), 「需要看到实际流量才能判断」 (protocol / client),
「规则集内容在线下载，测试器无法展开」 (remote set), IP version of a domain
target. Server: `POST /api/devices/{id}/explain` and the device checks pass
`settings.ruleSets` (`compiler.ExplainWithRuleSets`).

### 前置 / 后置 global rules, exclusions, 规则体检 (v0.11)

- `Rule.stage` (global rules only): `"pre"` = 前置, checked before every
  device / profile rule; `""` = 后置 (default; all existing rules). Effective
  order: 前置 global (layer `pre`) → device → node → 后置 global (`global`)
  → external → default. `Index` of `pre` / `global` entries is the position
  within that stage; labels are 「前置全局规则 #n」/「全局规则 #n」.
  `InheritGlobalRules` / `inheritGlobal` switch both stages. Unregistered
  gateway clients get 前置 then 后置.
- `GET /api/rules/global` returns one list, 前置 first. `PUT` takes the same
  shape; a rule sent with the `id` of an existing global rule keeps that id
  (exclusions refer to it), others get a new id; 前置 rules are stored first
  whatever the input order; an unknown `stage` is a 400. v0.22: a rule sent
  with `replaces: <id>` takes over from that global rule: devices and
  profiles that skip it skip the new rule too (never stored or returned).
- `Device.excludedGlobalRules` / `RuleProfile.excludeGlobal`: global rule ids
  this device / profile skips (deduped, <= 1000, never null; ids of deleted
  rules are ignored). `PUT /api/devices/{id}` keeps the list when the field
  is absent. Effective rules list excluded entries with `excluded: true`
  and `rule.enabled: false`.
- Subscriptions: 前置 global → profile → 后置 global → external → final; the
  warning `layer` gains `pre`; `index` is the stored position in its list.
- 规则体检: `GET /api/devices/{id}/rule-check`, `GET /api/rules/global/check`
  (前置 + 后置 as an unregistered client sees them) and
  `GET /api/rule-profiles/{id}/check` → `{findings: [{kind: duplicate |
  shadowed | partial, rule: Ref, by: Ref[] (<= 3), sameOutcome, items (<= 8),
  covered, total}]}` with `Ref = {effective, layer, index, label, out}`.
  Only plain destination conditions (domain, suffix, keyword, ip_cidr, inline
  rule sets of those) of an unconditional rule cover later rules; geosite /
  geoip / online sets / ports / inversion never do.
  v0.19 (additive, see "配置体检" below): geosite / geoip / online sets /
  ipIsPrivate cover by exact name and an OR of plain children by the union
  of their entries; each finding also has `severity, category, title,
  detail, fix`; new kinds appear; the profile check includes the external
  layers (only when some subscriber of that profile has `includeExternal`);
  the response gains `checks: Finding[]` (the full 配置体检 of that
  subject; the UI shows its non-conflict entries next to `findings`).

### 我的服务器 bookkeeping (v0.11)

`Relay.info` = `{note? (<= 2000 chars), provider?, price? (<= 64 chars, free
text), purchasedAt?, expiresAt? (YYYY-MM-DD), renewUrl? (http/https),
autoRenew}`: the user's own records, stored in `relays.info` (JSON). It never
changes the deploy spec, so saving it does not set `pendingDeploy`.
`POST /api/servers` accepts `info` on create; edits use
`PUT /api/servers/{id}/info` body `ServerInfo` (whole object) → `{server}`;
400 with problems on a bad date, expiry before purchase or a non-http(s)
renewal URL. The usage round raises alert `server_expiring` (ref
`server:<id>`): warn from 7 days before `expiresAt` (local date) unless
`autoRenew`, crit once expired (also with `autoRenew`, worded as "check the
renewal"); cleared when the date is removed or moved later.

### 规则库 / rule library (v0.22)

`model.Catalog` is a fixed, ordered list of 17 read-only categories
(`builtin-lan`, `builtin-ai`, …; `builtin-finance` since v0.23, `-apple-push`,
`-bt`, `-speedtest` and `-cn-more` since v0.24). A rule references them by name in
`match.ruleSet` like any user set, but they are never stored in
`Settings.ruleSets`; the prefix `builtin-` is reserved (400 for a user set).
Order matters: first match wins, see the comment in
`internal/model/catalog_data.go`.

A category is made of SagerNet geosite lists plus a few entries of our own,
minus the sites in `Except` (geosite lists) and `Drop`. `builtin-cn-more` comes
from felixonmars/dnsmasq-china-list instead (`model.ListSources`); whole
top-level domains in it are ignored. `geoip-cn` gets the ranges of
`model.GeoIPExtra`.
The lists are embedded (`internal/rulelists/data`, refreshed before a release
with `go run ./internal/rulelists/gen`), written to `<data>/rulelists` at boot
and refreshed once a day (direct, then `githubMirror`; a download with less
than half of the bundled entries is refused). They compile to sing-box
`type: local` rule sets `user-builtin-<x>` (domains) and `user-builtin-<x>-ip`
(IP ranges, never referenced by DNS rules). Geosite / geoip names that are
bundled compile to local files in ordinary rules as well.

- `GET /api/rule-library` → `{sets: [{name, label, desc, suggest:
  direct|proxy|block|ai, order, lists, count, own, optional}], updatedAt}`. `ai` =
  proxy, preferably one fixed exit. `optional` (v0.24): adding the whole library
  leaves this category switched off.
- `GET /api/rule-library/{name}?q=` → `{entries: string[], total}` (filtered
  by `q`, cut to a page; `total` counts all matches).
- `POST /api/rule-library/convert` body `{rules: [{enabled, match, target}],
  final}` → `{rules: [{from, category?, match, note, enabled, target}],
  skipped, changes: [{host, from, to, category?, listed}], changed, checked}`.
  Previews replacing the `lib-*` sets of v0.11–v0.21 by categories; saves
  nothing. `from` is the index of the old rule, `skipped` the old rules that
  could not be converted (inverted / nested), `changes` the sites whose target
  differs (cut, `changed` is the full number). 400 when no rule uses an old
  set.

The old `lib-*` sets are ordinary user sets now: no longer seeded or updated,
never replaced or removed automatically.

### 我的规则库 / Clash import (v0.11)

`UserRuleSet` gains optional display hints: `group` (<= 32 chars), `order`
(position in the group, 1 = first), `suggest` (`direct|proxy|block`) and
`origin` (source policy name). They never change routing.

`POST /api/rule-sets/import/preview` body `{text, group}` (text: a Clash
config — `prepend-rules` + `rules` + `append-rules` — or one rule per line,
`#` / `//` comments allowed, <= 1 MB) →
`{group, prefix, sets: UserRuleSet[], skipped: [{line, reason, after}],
stats: {rules, imported, dead, covered, final}, problems, warnings}`. Saves
nothing; the UI appends `sets` with `PUT /api/settings`. The list is cut
into consecutive runs of the same policy (one inline set each, named
`<prefix>-01`…, prefix `cN` unused), so referencing the sets in `order`
reproduces Clash first-match. A condition already used by an earlier rule
is dropped (`dead`), a domain covered by a suffix / keyword of its own set is
merged (`covered`). Rules a set cannot hold (GEOSITE / GEOIP, RULE-SET,
PROCESS-NAME, …) are listed in `skipped` with `after` = sets before them
(where to add an equivalent rule by hand; such a rule also starts a new
set); `after = -1` for malformed lines and MATCH / FINAL (`stats.final` =
its policy: the default outbound). `GEOIP,LAN` becomes the private ranges.
Rules after MATCH / FINAL are dropped (never reached), the `src` option turns
IP-CIDR / GEOIP,LAN into source conditions, an inverted / nested GEOIP,LAN
becomes the private ranges with the inversion kept, and a rule a set cannot
hold (nested geoip, unsupported regex …) keeps its place in `skipped`.
`problems` block the import: a group name already in use, more than 128 rule
sets in total (raised from 64), or settings over 768 KB afterwards (every
settings screen PUTs the whole settings, 1 MB body limit).

### 模拟请求 / simulate (v0.11)

`POST /api/simulate` body `{deviceId, targets: string[] (1-8; URL, host[:port] or IP), via?: "proxy"|"gateway"}`
→ `{via, device: {id, name, access, gateway}, results: SimResult[]}` (same
order as `targets`, blank entries dropped). `via` defaults to the device's
own path (gateway for a gateway-only device, else proxy); `proxy` needs a
proxy device, `gateway` a device with IP / MAC identifiers (400 otherwise).

`SimResult` = `ExplainResult` plus:
- `target`: the input; `via`.
- geosite / geoip / remote user rule sets are expanded (downloaded and
  decompiled with the same 24 h cache as the subscription rule sets, under
  `<data>/subscribe/rulesets`); `ruleSetsUsed: [{kind: geosite|geoip|user,
  name, rules, error?}]`. A set that cannot be fetched, or a set rule with
  conditions the evaluator does not model (source IP, process …), stays
  uncertain as in the rule tester.
- via gateway, a domain target is resolved with the server's resolver (first
  IPv4, else first address): `resolvedIp`; IP conditions (ip_cidr, geoip,
  private, IP version) match it while domain conditions match the name
  (sniffed). `dnsError` when resolution failed (IP conditions then never
  match). Via proxy a domain target is never resolved (sing-box does not).
- `steps: [{effectiveIndex, layer, layerIndex, verdict: no|unknown|yes, why?,
  outbound, note?}]`: every enabled rule evaluated up to the verdict, at most
  300 (`stepsTruncated`).

## 配置体检 / 规则走向 (v0.19)

One list of findings over the whole configuration (rule conflicts, exits,
备用节点, DNS leaks) and the per-subject rule graph. Pure checks in
`internal/configcheck`; no network (failover state and gateway state are
read from memory; when the gateway is enabled the current state is compiled
once with the gateway active and its `dns.rules` are inspected).

```
Finding = {id, kind, severity: "danger"|"warn"|"info",
  category: "conflict"|"exit"|"dns"|"failover",
  scope: {type: device|unknown|global|profile|gateway|system, id?, name},
  rules: RuleRef[], title, detail, fix, action?}
RuleRef = {layer: pre|device|node|global|external|profile|default|final,
  layerIndex, effective /* 1-based among the subject's enabled rules; the
  default / final row is last; 0 = n/a */, ruleId?, label, link? /* UI route */}
Action  = {type: "link", to, label} | {type: "setting", key:
  "profile.geoipNoResolve" | "gateway.dnsIPv4Only", id? /* profile id */, label}
```
`id` = `kind:scopeType:scopeId[:extra]:refs` (refs = rule ids, or
`layer#index` without one); stable across calls.

Kinds (severity):
- conflict: `duplicate` / `shadowed` / `partial` (warn when the exit differs,
  info when it is the same; info when the covered rule is an external
  subscription rule), `catchall` (warn; info when it is the last rule and
  goes to the default, or covers one network only — tcp / udp), `invert_broad`
  (info), `ip_only_proxy` (proxy path: an IP-only rule never matches domain
  requests; warn for a non-private geoip with another exit than the default
  and no geosite of the same name to the same exit, else info; external
  subscription rules: always info, one finding per subscription),
  `ip_before_domain` (gateway path: a geoip / ≥ /16 public prefix before
  domain rules with other exits; info), `target_collapsed` (profile: global
  rules pointing at nodes become a group in subscriptions; info).
- exit: `exit_disabled` (warn), `exit_removed` (danger), `exit_dead` (danger:
  last latency test failed or the node's relay is failed / unreachable /
  not deployed, and no 备用节点), `group_all_down` (danger, live failover).
  One finding per subject and exit, listing every rule (and the default)
  that uses it.
- failover: `backup_disabled` (info), `failover_layer` (warn: device default
  has 备用节点 but node / external rules still target the primary without
  backups), `ext_target_collapsed` (info: external rules collapsed to the
  device's default node).
- dns: `dns_sub_geoip_resolve` (profile: GEOIP before a proxy rule / final
  without no-resolve → warn with setting action; without it a
  plain IP rule is an info for Quantumult X only; with `geoipNoResolve` on,
  still warn for an IP condition rendered as a
  logical rule — next to a port / network / source condition, inverted, or
  inside AND / OR / NOT — which cannot carry no-resolve),
  `dns_gw_iponly_node` (warn; reported for devices / 其他设备 with their
  real fallback, never for the global list alone; a user rule set without any
  domain counts as IP-only),
  `dns_gw_remote_set` (warn: a direct / block rule uses a user rule set that
  is not on this machine yet, in front of something that goes to
  a node; if the set has IP ranges, those names are asked locally first),
  `dns_gw_mirror_shadow` (danger; read from the compiled DNS rules, only for
  a direct / block rule whose mirror drops port / network — the v0.19
  compiler no longer produces it), `dns_gw_ipv6_bypass` (gateway
  active + LAN global IPv6: danger with setting action, info when
  `dnsIpv4Only` is on, link to `/gateway?tab=network`), `dns_gw_remote_hostname`
  (warn, link to `/gateway?tab=network`), `killswitch_off`
  (warn), `gateway_dns_fallback` (info, enabled but not running),
  `dns_direct_plaintext` (info, gateway active and DNSDirect is udp / tcp),
  `dns_node_hostname` (info, nodes in use whose server is a hostname,
  chained nodes excepted), `dns_gw_local_public` (v0.34, warn, gateway
  enabled: 本地解析 records with an IPv4 that is not RFC 1918 / 100.64/10;
  one aggregate finding listing up to 5, link to `/gateway?tab=dns`).
  `killswitch_off` and `gateway_dns_fallback` link to `/gateway`. v0.35: the
  links name the 旁路由 page tab (`?tab=devices|dns|network`); findings and
  graph rules of the 其他设备 subject link to `/gateway?tab=devices`.

`GET /api/config-check` → `{findings: Finding[], summary: {danger, warn,
info}, checkedAt}` over the global rules, every enabled device, the
gateway's unregistered devices (gateway enabled, policy allow), every rule
profile (external layers of every enabled subscription that imports rules
included when some subscriber of the profile has `includeExternal`) and the
gateway / system settings; sorted danger → warn → info.
A finding about global rules only is listed once (the most serious one among
the subjects that have it), not per inheriting device. Findings graded
against a fallback (`ip_only_proxy`, a last-rule `catchall`,
`dns_gw_iponly_node`) are not made for the global list alone, which has no
fallback of its own; the devices / 其他设备 evaluating it report them.

`POST /api/config-check/apply` `{action: "profile.geoipNoResolve", id}` |
`{action: "gateway.dnsIPv4Only"}` → turns the setting on (profile: saved,
no apply needed; gateway: same validation, save and apply as
`PUT /api/gateway/settings`) and returns the new check plus `apply:
ApplyResult` when an apply ran. 400 for an unknown action or a missing id,
404 for an unknown profile, 400 with problems when validation fails.

`GET /api/config-graph?device=<id>` | `?unknown=1` | `?profile=<id>` →
```
{subject: {kind: device|unknown|profile, id?, name, via: ["proxy","gateway"], note?},
 rules: [{n, layer, layerIndex, ruleId?, label, summary /* 「访问 openai.com 时」 */,
          exit /* exit ref */, backups: [ref], dns?: {kind: remote|direct|node|client,
          label, leak}, findings: [finding id], dead, link?}],   // last row: default / final
 exits: [{ref, kind: direct|block|node|relay|failover|group|server|ext|builtin,
          label, detail?, members: [ref], chain: [ref], server?: {id,name},
          extSub?: {id,name}, health: ok|down|disabled|removed|unknown, latencyMs?,
          auto? /* group: members also added by name (Include) */}],
 findings: Finding[]}
```
Exit refs: `direct`, `block`, `drop`, `node:<id>`, `relay:<id>`,
`failover:<primary>,<backup>…` (a rule / default with 备用节点), and for
profiles `proxy`, `auto`, `server:<id>`, `ext:<id>`, `group:<id>`. Every ref
in `members` / `chain` is itself in `exits`. A profile group's `members`
include the enabled server / external-subscription nodes its Include /
Exclude keywords add (as the rendered group does). The last row's label is
「默认出口」 (devices / 其他设备) or 「兜底」 (profiles). `dead`: shadowed / duplicate,
or after a catch-all. DNS: proxy path — node rules `remote`, direct
`direct`; gateway path — node rules `node` (经节点 RemoteDNS), direct
`direct`, `leak` for IP-only node rules with a local fallback and mirror
shadows; profiles — `client` / `remote`, `leak` from the first GEOIP rule
without no-resolve on. 400 without a subject, 404 for an unknown device /
profile, or `unknown` while the gateway is off or blocks unknown devices.

## 实时网速 / live device speed (v0.16)

`GET /api/devices/activity[?fast=1]` →
```json
{ "available": true, "gatewayActive": false,
  "intervalSec": 2,
  "polledAt": "2026-11-30T10:00:00Z",
  "devices": { "my-laptop": {
     "online": true, "connections": 3, "upload": 123, "download": 4567, "lastSeen": "2026-11-30T10:00:00Z",
     "proxyConnections": 3, "gatewayConnections": 0, "sourceIp": "", "gatewayLastSeen": null,
     "upRate": 1270, "downRate": 1258291 } } }
```

- `upRate` / `downRate` (always present, integer bytes/s): the device's
  speed over the last poll window, proxy + 旁路由 paths together. For every
  live connection with an `id` the poller takes the bytes moved since the
  previous poll (a new connection counts in full; a counter that went
  backwards counts as 0), sums them per device, and divides by the seconds
  between the two polls. Connections that closed between polls are no longer
  listed, so their last bytes are not counted; a device with no live
  connections reports 0. Connections whose outbound cannot be mapped (topology
  `unmapped`) still count for the device. The first poll after start and the
  first poll after a failed poll report 0. Rates are integers (truncated).
- `intervalSec`: the poll interval in effect right now, in whole seconds:
  `2` while a fast lease is live, otherwise `10` (v0.32: `1` while the 连接
  page's lease is live, see "Connections"). `GET /api/topology`'s
  `live.intervalSec` reports the same value.
- `polledAt`: time of the last successful poll (`null` before the first
  one); it is kept across a failed poll, which sets `available:false`.
- `?fast=1` (or `?fast=true`): starts or renews a 15 s **lease** during which
  the background poller reads the Clash API `/connections` every 2 s instead
  of every 10 s. The request itself never polls or waits for a poll: it
  answers with the current snapshot at once. When the lease was not already
  live the poller is woken to poll right away (unless it polled within the
  last second). Polls run on one goroutine, so many fast requests never poll
  more often than every 2 s and never overlap. A device page renews the lease
  with every 2 s refresh and stops when hidden or closed; the cadence then
  falls back to 10 s within 15 s. Other clients see the faster `polledAt`
  updates while any lease is live.

The web UI rules editor's code mode (YAML or JSON) edits exactly the body of
`PUT /api/devices/{id}/rules`, `PUT /api/nodes/{id}/rules` and
`PUT /api/rules/global`: `{"rules": [Rule]}` with the same field names
(`match`, `outbound`, `backups`, `enabled`, `note`, and `stage` for global
rules). The UI converts YAML to JSON before sending; the server accepts JSON
only. Validation errors keep their `设备 <name> 规则 #N:` / `节点 <name> 规则
#N:` / `前置全局规则 #N:` / `全局规则 #N:` prefixes so the UI can point at the
rule.

Changelog v0.16: `upRate`, `downRate`, `intervalSec`, `polledAt` and `?fast=1`
on `GET /api/devices/activity` (additive; without `?fast` the poll cadence is
unchanged at 10 s). No schema migration.

## 备用节点 / failover (v0.16)

A device default outbound and any rule outbound (device rules, node rules,
global 前置 / 后置 rules) can carry an ordered list of **备用节点**:
`[primary, backup1 … backupN]`, N ≤ 8. When the primary is unusable the
traffic moves to the first healthy backup; when a higher-priority member is
healthy again it moves back. With no backups nothing changes: the compiled
config is byte-identical to v0.15. Out of scope: `gateway.unknownOutbound`,
rule-set download detours, subscription profiles and external-subscription
rules (those keep one outbound).

### Fields

- `Device.backupOutbounds: OutboundRef[]` — always present (`[]` when none).
- `Rule.backups: OutboundRef[]` — every rule layer; **omitted** when empty.
- Entries are `node:<id>` or `relay:<id>` only (stored canonical), and only
  when the primary itself is `node:` / `relay:`.

`POST /api/devices`, `PUT /api/devices/{id}`:

| `backupOutbounds` in the body | create | update |
|---|---|---|
| absent / `null` | `[]` | the stored list is kept, then silently sanitized against the (possibly new) `defaultOutbound`: cleared when it is not node/relay, entries equal to the primary and repeats dropped |
| present (even `[]`) | the list | replaces the list; strictly validated |

So a client that PUTs `defaultOutbound` alone (e.g. 全部直连) keeps working.
Rule lists are full replacements (`PUT /api/devices/{id}/rules`,
`PUT /api/nodes/{id}/rules`, `PUT /api/rules/global`): a client that drops
the `backups` key drops the backups, so clients must echo it.

### Validation (400, also for disabled devices / rules)

Problems use the usual location prefix (`设备 X 默认出口:`, `设备 X 规则 #i:`,
`节点 X 规则 #i:`, `全局规则 …`) and are returned in `problems`:

| Condition | Message |
|---|---|
| backups set but the primary is direct / block / drop | `只有走节点（或中转机）时才能设置备用节点，直连 / 拦截不能设置` |
| more than 8 | `备用节点最多 8 个` |
| an entry that is not `node:` / `relay:` | `备用节点 i（"x"）无效：只能选节点或中转机，不能是直连 / 拦截` |
| an entry equal to the primary | `备用节点 i 和主节点相同` |
| a repeated entry | `备用节点 i 与备用节点 j 重复` |
| unknown node / relay | `备用节点 i 引用的节点 #N 不存在` / `备用节点 i 引用的中转机 #N 不存在` |

A backup server without the relay role is reported like a primary
(`服务器 X 没有开启中转功能 …`).

### Compiled config

Each distinct ordered member list becomes one sing-box `selector`, appended
after the node and relay outbounds (sorted by tag); identical lists share
one selector, a different order is a different selector:

```json
{"type":"selector","tag":"fo-3a9c0e1b2d4f","outbounds":["node-1","node-4","relay-2"],"default":"node-1","interrupt_exist_connections":true}
```

- Tag: `fo-` + the first 12 hex chars of sha256 over the member tags joined
  by `,`. It is never a node / relay tag (`RefFromTag` rejects it).
- The route rule (and the device fallback) routes to the selector instead of
  the primary. Block / drop rules are unchanged.
- Backup nodes and relays are emitted even when disabled (like a disabled
  primary); a referenced node never silently goes direct.
- `interrupt_exist_connections`: a switch cuts the connections of the member
  left, so clients reconnect at once (also when switching back).
- Gateway DNS: a node-routed rule / fallback with backups resolves through
  `dns-via-fo-<hash>` (detour `fo-<hash>`), so DNS follows the active member.
  With every member down, DNS fails too; it never falls back to dns-direct.

### Failover controller

The control plane (not sing-box) decides. Every 20 s (and ~1 s after each
apply) it runs a Clash API delay test (`Settings.latencyTestUrl`, 5 s
timeout) on every distinct member, then for each selector picks the **first**
member in order that is not `down` (a disabled backup is never picked; a disabled
primary keeps its meaning) and switches with `PUT /proxies/{tag}` — sing-box
is never restarted.

- A member goes `down` after 2 consecutive failed tests and `up` after 2
  consecutive good ones; a new member (after a restart / upgrade, or a newly
  added backup) starts `unknown` and needs the same 2 results. An `unknown`
  member is not proven bad: it may be chosen, but the selector never leaves
  a member that is not `down` just to reach an `unknown` one.
- When every member is `down`, the selector stays on (or returns to) the
  **primary**: traffic fails, never direct.
- If the Clash API cannot be asked (sing-box restarting), nothing changes.
- When an apply fails (or the boot apply fails and the previous
  `config.json` is started), the controller follows the `fo-*` selectors of
  the `config.json` on disk.
- The selector is read every round, so a choice restored from sing-box's
  cache file, a restart, an upgrade handover or a rollback is corrected
  within one round.
- Every switch is logged: `failover: switched group=fo-… from=node:1
  to=node:4 reason=主节点不可用|备用节点不可用|已恢复，切回更高优先级|所有节点都不可用，回到主节点|同步运行状态`;
  `failover: all members down, staying on primary` once per episode.

`GET /api/failover`:

```json
{
  "intervalSec": 20,
  "groups": [
    {
      "tag": "fo-3a9c0e1b2d4f",
      "members": ["node:1", "node:4", "relay:2"],
      "key": "node:1,node:4,relay:2",
      "active": "node:4",
      "activeIndex": 1,
      "allDown": false,
      "since": "2026-11-30T10:00:00Z",
      "health": [
        {"ref": "node:1", "state": "down", "latencyMs": -1, "error": "delay test \"node-1\": An error occurred in the delay test", "checkedAt": "…"},
        {"ref": "node:4", "state": "up", "latencyMs": 182, "error": "", "checkedAt": "…"},
        {"ref": "relay:2", "state": "unknown", "latencyMs": -1, "error": "", "checkedAt": null}
      ]
    }
  ]
}
```

`groups` lists the selectors of the last applied config (`[]` when none).
Find the status of a device / rule with `key == [primary, ...backups].join(",")`
(a list edited but not applied yet has no entry). `active` is `""` and
`activeIndex` `-1` while unknown (e.g. sing-box not running); `activeIndex`
0 = primary, 1 = 备用1 …; `since` is when `active` last changed.

### Explain / simulate

`ExplainResult.backups` and `steps[].backups` (omitted when empty): the
matched rule's backups, or the device's `backupOutbounds` on the `default`
layer. `outbound` is always the primary.

### Delete protection

A node / relay used as a backup anywhere cannot be deleted, exactly like a
primary reference (409, same wording). A device that refers to it only
through backups is named with `（备用）`, e.g. `设备 tv（备用）, study`.
External-subscription refreshes and server inbound removal keep such nodes.

### Migration (user_version 13)

Adds `devices.backup_outbounds` and `backups` on `rules`, `node_rules` and
`global_rules` (JSON arrays, default `[]`). Older `.sybak` archives restore
and migrate with empty lists; a new archive carries the backups.

## 我的服务器 / servers (v0.9)

A VPS the user bought becomes an exit (and optionally a relay) in one
wizard: the panel logs in over SSH (same TOFU host key, sealed credentials
and job machinery as 中转机), deploys ONE sing-box under the existing
`switchyard-relay` unit, and turns every exit inbound into a generated node.
Modes: **直接当出口** (`roleRelay:false`, inbounds), **中转 + 出口**
(exit record with `viaRelayId` = a relay record; its generated nodes are
compiled with `"detour":"relay-<via>"`), **只当中转机** (the v0.7 relay:
`roleRelay:true`, no inbounds). One host = one record = one sing-box; a
record may have both roles (`ss-in` stays the first inbound, byte-identical).

### Model (additive fields of the relay JSON)

| field | type | meaning |
|---|---|---|
| `roleRelay` | bool | the ss2022 relay inbound `ss-in` is deployed (all pre-v0.9 rows: true) |
| `inbounds` | InboundView[] | exit protocols (below) |
| `viaRelayId` | int\|null | generated nodes dial through this relay record |
| `viaRelayName` | string | its name |
| `viaExtraIds` | int[] | v0.31 额外中转: more relays, in order, the generated nodes can also go through (always an array, `[]` = none). Requires `viaRelayId`; never the server itself, `viaRelayId` or twice; each must have the relay role; at most 8. Each gives every generated node a relay variant `"<node> · 经 <relay>"`, chosen by hand only; see "Relay variants (v0.31, 额外中转)" |
| `viaExtras` | `[{id, name}]` | v0.31 read-only: `viaExtraIds` with their names (`#<id>` for one that is gone; always an array) |
| `sshViaId` | int\|null | v0.27 连接方式: the SSH login (probe, deploy, uninstall, usage export, 下载订阅经由) goes through this server; see "Login through another server (v0.27)" |
| `sshViaName` | string | its name |
| `firewallAuto` | bool | open the ports in ufw/firewalld on deploy (default true) |
| `exitAllowPrivate` | bool | default false: exit inbounds may not reach private/LAN IPs (server rule `{"inbound":["sy-*"],"ip_is_private":true,"action":"reject"}`) |
| `keepDirect` | bool | v0.29 保留直连节点 (default true, also for exits that existed before): with `viaRelayId`, subscriptions also get every node of this exit as it is — the exit's own address and public port — named `"<node> · 直连"` (unique within the profile; the node behind the relay keeps its name). It is right after that node in the groups chosen by hand (节点选择, the server group, custom `select` groups, Clash `GLOBAL`; in a custom group the twins follow its `include` / `exclude` keywords: an `exclude` match keeps a twin out, an `include` match brings it in even without its node, so `include: ["直连"]` is a group of only direct nodes), never in automatic ones (自动选择, `url-test` / `fallback` / `load-balance`); rule targets keep pointing at the relayed node. Quantumult X, Shadowrocket and links list it right after the node at the 转发端口. No twin where that node itself stays direct (relay or 转发端口 not ready). v0.30: the gateway gets the same twins as nodes of their own (`Node.directTwin`, see 「Direct twins」; turning it off while one is used → 409 `direct_twin_in_use`). No deploy needed: applied at once |
| `exitDns` | string | v0.13 出口 DNS: resolver the exit uses for destinations. `""` (default) = the server's system resolver (`/etc/resolv.conf`); otherwise `1.1.1.1` (= udp), `udp://` `tcp://` `tls://` `quic://` `https://…/dns-query` `h3://…`, optional `:port`. A server addressed by name is bootstrapped by the system resolver. Rendered as sing-box `dns.servers` `exit-dns` + `dns.final` + `route.default_domain_resolver`; the private guard keeps resolving and rejecting private answers. Ignored on relay-only records; a change marks `pendingDeploy`. Invalid → 400 |
| `pendingDeploy` | bool | the desired spec differs from what was last deployed (also true before the first deploy and after an uninstall) |
| `securityGroupPorts` | string | e.g. `TCP/UDP 443、TCP/UDP 31234` — what to open in the cloud security group |
| `natPorts` | `[{public, local}]` | v0.21 NAT machine: the ports the provider forwards (max 1000, each side unique). `[]` (default) = a normal server. Every stored port (`inbounds[].port`, `listenPort`) is the **local** one; see "NAT machines (v0.21)" |
| `publicListenPort`, `inbounds[].publicPort` | int | v0.21 read-only: the port clients dial (equal to the local port unless NAT) |
| `portRange` | string | v0.29 放行的端口区间: the ports opened in the cloud firewall, e.g. `30000-30100, 40000` (stored normalized: parts sorted and merged; `""` = none). Ignored on NAT machines. See "放行的端口区间 (v0.29)" |
| `portsOutsideRange` | string[] | v0.29 read-only: what clients dial outside `portRange`, e.g. `VLESS Reality（443）`, `中转（31234）` (`[]` without a range) |
| `portRangeFree` | int | v0.29 read-only: ports of `portRange` (≥ 1024) nothing of this server uses; `-1` = no range applies |
| `generatedNodeCount` | int | nodes generated by this record |

`InboundSpec` (stored as JSON in `relays.inbounds`):

| field | protocols | notes |
|---|---|---|
| `key` | all | `^[a-z0-9][a-z0-9-]{0,31}$`, unique per server; assigned by the server on create (catalog id, then `-2`, `-3`…) and stable afterwards; server inbound tag `sy-<key>` |
| `protocol` | | `vless vmess trojan shadowsocks hysteria2 hysteria tuic anytls shadowtls naive snell socks http mixed` |
| `port` / `portAuto` | all | `0` on input = random free port 20000-60000 (`portAuto:true`, may be re-picked on deploy when busy); not the SSH port; conflicts are checked per (port, TCP/UDP) including the relay port |
| `security` | vless vmess anytls http | `none`/`tls`/`reality` (trojan hysteria* tuic naive: always tls; reality: vless and anytls only) |
| `tlsMode`, `domain`, `acmeEmail` | TLS | `self` (default: a self-signed ECDSA P-256 cert, 10 years, pinned in the client by SPKI `certificate_public_key_sha256`) or `acme` (top-level `certificate_providers`, never inline `tls.acme`; the domain must resolve to the server and 80/443 be reachable) |
| `transport`, `path`, `serviceName` | vless vmess trojan | `tcp ws grpc httpupgrade http` (vmess/trojan: tcp ws grpc); default path `/` + 8 random chars, service name 8 random chars; vmess+grpc requires TLS |
| `flow` | vless | `xtls-rprx-vision` only with transport tcp and TLS/Reality |
| `method` | shadowsocks | `2022-blake3-aes-128-gcm` (default), `2022-blake3-aes-256-gcm`, `2022-blake3-chacha20-poly1305`, `aes-128-gcm`, `aes-256-gcm`, `chacha20-ietf-poly1305`, `xchacha20-ietf-poly1305` |
| `obfs`, `masquerade` | hysteria2 / hysteria | hysteria2 `""`/`salamander`/`gecko` + optional https masquerade URL; hysteria `on`/`""` |
| `congestion` | tuic | `bbr` (default) `cubic` `new_reno` |
| `upMbps`, `downMbps` | hysteria | default 100/100 (client 50 up / 100 down) |
| `version` | snell | 5 (default, client speaks v4) or 6 |
| `realityTarget` | reality | hostname (not an IP) the server can reach over TLS 1.3 on 443; default `www.microsoft.com` |
| `handshakeSite`, `innerPort` | shadowtls | public site with a valid certificate (the client verifies it); `innerPort` = loopback ss2022 port, server-assigned |
| `name` | | initial name of the generated node (default `<server> · <label>`) |

The view adds `label`, `nodeId`, `nodeName`, `lastDelayMs`, `l4`
(`["tcp"]`, `["udp"]`, `["tcp","udp"]`), `realityPublicKey` and
`certNotAfter`. Keys, passwords, the Reality private key and certificate
keys live in `relays.inbound_secrets` (AES-GCM sealed `ServerSecrets`, AAD
`switchyard-server-inbounds:<id>`, same key file as SSH credentials) and are
never returned or logged (job output is redacted). Material is generated
when an inbound is added, kept for existing keys, never regenerated on
redeploy (configs are deterministic), and dropped for removed keys at the
next successful deploy. Naive uses its own self-signed cert valid 180 days
(Cronet rejects longer ones); deploy re-issues it (same key) below 30 days,
the health check warns below 14 days.

L4 per protocol (firewall / security group; the service step waits for the
listen-wait set): vless vmess trojan anytls shadowtls http snell → TCP;
socks mixed → TCP+UDP (listen TCP); hysteria2 hysteria tuic → UDP;
shadowsocks naive → TCP+UDP.

Nodes gain `serverId`, `serverInbound`, `serverName` (generated nodes;
v0.30 also `directTwin`, v0.31 `viaTwin`, see below).
Generated nodes are upserted in place on every deploy (id, name, enabled and
rules are kept; outbound, summary, source and `relayId = viaRelayId` are
overwritten). PUT `/api/nodes/{id}` on one may change only `name`/`enabled`
(another outbound or relayId → 409 `server_managed`); DELETE and batch
delete / setRelay are refused the same way.

**Names of generated nodes (v0.30).** A new generated node is named
`"<server name> · <protocol label>"` (or the protocol's own `name`). A PUT of
the server (`/api/servers/{id}` or `/api/relays/{id}`) that renames it (or a
protocol's `name`) renames its nodes at once, no deploy needed: a node whose
name is still the automatic one under the old names gets the new one, and
on a server rename a node (of a protocol without its own `name`) whose name
starts with `"<old server name> · "` gets `"<new server name> · "` instead
(the rest kept: names from an older label wording or an earlier version
follow too). The label stays the one the node has: a PUT that only changes
a protocol's transport / security / method renames nothing; the next deploy
renames a node whose name is `"<server name> · <any label of that
protocol>"` to the label it now has. Any other name was given by hand
(PUT `/api/nodes/{id}` `name`) and is kept: the PUT response lists them in
`keptNodeNames` (`[]` when none; the UI shows them after 编辑登录信息).
There is no separate flag: a name of the automatic form counts as automatic.
`source` (the group on the 节点 page) becomes the new server name on every
generated node. Ids never change, so devices, rules, groups and backups that
pick a node keep working; subscriptions use the node names, so subscribers
see the new names after updating.

**Direct twins (v0.30, 保留直连节点 on the gateway).** While an exit has
`viaRelayId` and `keepDirect`, each of its generated nodes has a direct twin:
another generated node (`directTwin: true`, same `serverId` /
`serverInbound`, `relayId: null`) with the same outbound — the exit's own
address and public port (the NAT mapped port) — named
`"<node> · 直连"` (the node's name cut to fit 128 characters, never the
suffix). It is compiled as a plain `node-<id>` outbound without `detour`
(the node itself keeps `detour: relay-<via>`), so it can be speed-tested,
picked as a device's exit, in rules, as 备用节点 and in 规则方案 groups like
any node. The twin keeps its id across deploys and edits; outbound,
wrapper, summary, `source` and name follow its node (the name too after a
hand rename of the node); `enabled` (copied when it is created) and rules
are its own. PUT `/api/nodes/{id}` of a twin may change `enabled` only (a
different `name` → 400 「直连节点的名字跟着…」); DELETE → 409
`server_managed` 「…请到服务器详情里关掉「同时保留直连节点」」. Twins are
created and removed with the server: by a PUT that sets `viaRelayId` or
turns `keepDirect` on (applied to the gateway at once, no deploy), by a
deploy that adds a protocol; removed when `viaRelayId` is cleared,
`keepDirect` is turned off, the protocol or the server goes. A twin still
used (device, node or global rules, settings, and — for clearing
`viaRelayId` / turning `keepDirect` off — a 规则方案 rule target, final
target or custom group member `node:<twin id>`) blocks that: PUT → 409
`direct_twin_in_use` `{refs}` (nothing is saved; when `viaRelayId` is
cleared the message says to point them at the node itself, which is direct
then), deploy / delete → 409 `inbound_in_use` like the other generated
nodes. A removed twin never comes back with the same id. Automatic choices
leave twins out unless they are the device's own pick: on a device with a
规则方案, a `server:<id>` target resolves to the nodes behind the relay (a
twin only when it is the device's default exit), url-test / fallback /
load-balance groups never add twins by name, and a `select` group adds them
by name only when its keywords match no other node, enabled or not (e.g.
`include: ["直连"]`): a disabled node behind the relay is never replaced by
its twin. In subscriptions the
twin row is not a node of its own (they build their own twin, see
`keepDirect`); a custom group member `node:<twin id>` stands for that
subscription twin. The server view (`inbounds[].nodeId`), deploy delays and
the health check use the node behind the relay; `generatedNodeCount`
counts twins too.

**Relay variants (v0.31, 额外中转).** One exit can be reached through
more than one relay: `viaRelayId` is the primary relay (主中转) and
`viaExtraIds` the extra ones. For each extra relay R every generated node
of the exit has a relay variant: another generated node (`viaTwin: true`,
same `serverId` / `serverInbound`, `relayId: R`, `directTwin: false`) with
the same outbound, compiled with `"detour":"relay-<R>"` (relay-R is emitted
even while R is 停用: never silently direct), named
`"<node> · 经 <R's name>"` (the node's name cut first to fit 128
characters, never ` · 经 `). Like a direct twin it keeps its id across
deploys and edits; outbound, wrapper, summary, `source` and name follow its
node (a hand rename of the node, a server rename, and a rename of R all
rename it); `enabled` (copied when it is created) and rules are its own; a
changed outbound resets its delay. PUT `/api/nodes/{id}` may change
`enabled` only (another `name` → 400 「这个节点的名字跟着「…」走」); DELETE →
409 `server_managed` 「这是服务器「X」经「R」的节点，请到服务器详情的「经过哪台中转」里去掉「R」」.
Variants are never chosen automatically, exactly like direct twins: a
`server:<id>` target, url-test / fallback / load-balance groups and keyword
auto-members leave them out; a `select` group adds them by name only when
its keywords match no other node (e.g. `include: ["丽萨"]`). Order
everywhere (节点 page, 节点选择, server groups, select groups, Clash
`GLOBAL`): the node, its variants in `viaExtraIds` order, then its 直连
twin. The direct twin stays one per protocol and depends on the primary
relay only. The server view (`inbounds[].nodeId`), deploy delays and the
health check use the node through the primary relay (a deploy also tests
the enabled variants and saves their latency, outside its result).

Variants are created by a PUT that adds an extra relay (applied to the
gateway at once, no deploy of the exit) or, before the first deploy, by
that deploy; removed when the relay leaves `viaExtraIds`, `viaRelayId` is
cleared, the protocol or the server goes. A variant still used (device,
node or global rules, settings, 规则方案 rule target / final target /
group member `node:<id>`) blocks taking its relay off: PUT → 409
`via_twin_in_use` `{refs}` 「经「R」的节点还在被使用：…。请先把这些出口改成对应的原节点…」
(nothing is saved). A relay that is any server's extra relay cannot lose
its relay role (409 `relay_in_use` 「服务器 B 把它当作额外中转」) or be
deleted (409 `relay_referenced`); `?detach=1` never makes generated nodes
direct (it detaches only nodes of the user's own: `detached` lists only
those). Setting `viaRelayId` to one of the current extras swaps the two:
every node id keeps its route (and delay, and whatever picked it), the
node through the new primary gets the primary name, the old primary takes
the extra's place in `viaExtraIds`. The deploy and the Trojan takeover never
change `viaExtraIds`.

Subscriptions: an extra relay R carries the exit for subscribers like the
primary does: R's 订阅中转 `sub-in` gets the exit's destinations and R gets
the 转发端口 `fwd-<exit>-<key>` (ports from its NAT ports or 放行的端口区间),
and R is redeployed by itself (saved credentials) after the PUT, exactly
like a relay that became primary; a relay that is nobody's extra keeps its
config and hashes (no redeploy on upgrade). Each node then also comes as
`"<node> · 经 <R>"` (made unique with ` 2`… like twins), right after the
node and before its 直连 twin, in the groups chosen by hand only (节点选择,
the server group, custom `select` groups by member or keyword, Clash
`GLOBAL`), never in 自动选择 / url-test groups; a custom group member
`node:<variant id>` stands for it. In a custom `select` group a variant
follows its node when the node is in it (unless an `exclude` keyword
matches the variant's name), and joins by an `include` keyword of its own
only when the keywords match no node at all, as on the gateway: `include:
["丽萨"]` is a group of the nodes by way of 丽萨美国, while a region keyword
like `美国` that matches nodes never pulls in another country's
`"… · 经 丽萨美国"`. Clash and sing-box dial it through R's
`sub-in` (`dialer-proxy` / `detour` `中转 · <R>`), or by way of R's
转发端口 where the client cannot chain it; Quantumult X, Shadowrocket and
links only by way of R's 转发端口. A variant that cannot really go through
R (not deployed yet, no forward port) is left out with a warning, never
rendered as a direct node. While R waits for its deploy, Clash and sing-box
chain a variant through R's `sub-in` only if R's last deploy already let
subscribers through to this exit (R planned 转发端口 for it); right after R
was added it is left out (or dialled at a 转发端口) until R is deployed.
After a deploy of the exit the variants are delay-tested too (their
latency is saved; the deploy result and the health check stay with the
nodes through the primary relay). Sharing a variant
(`GET /api/nodes/{id}/share`) gives the link of its node, direct to the
exit; its warning says so (「…不经过「R」…」). The exit's security group must let R's IP in
too (the `chain_unreachable` hint lists the extra relays' addresses).

The ShadowTLS node is an ss2022
outbound (`udp_over_tcp`) plus a wrapper compiled as `node-<id>-stls`
(`detour` chain node → wrapper → relay); activity attributes `-stls` to the
node.

Naive nodes (imported or generated) need a sing-box that can run Cronet:
CGO builds (Docker image, Homebrew) or `libcronet.so` next to the binary
(the release tarball / install.sh now install it). Otherwise imports skip
naive lines and the compiler rejects them with
「本机的 sing-box 缺少 libcronet，无法使用 Naive 节点」 (`SWITCHYARD_NAIVE=1|0`
forces the answer).

### Catalog: `GET /api/servers/catalog`

`{entries: CatalogEntry[], unsupported: string[], realityTargets: string[], naiveAvailable}`.
An entry is `{id, protocol, label, short, tags, reason, recommended,
preselected, l4, listenUDP, defaultPort, preset: InboundSpec, params,
danger, available, unavailableReason, shareable}`. Order: `vless-reality`
(推荐, preselected, 443), `hysteria2` (推荐, preselected, 443/udp,
salamander), `ss2022` (推荐·备用), `tuic`, `anytls`, `vless` (custom), `vmess`,
`trojan`, `shadowsocks`, `hysteria`, `shadowtls`, `naive` (`available` only
with Cronet), `snell`, `socks`, `http`, `https`, `mixed` (danger,
「不加密·不适合翻墙」). `unsupported`: Hysteria2 端口跳跃, WireGuard/Tailscale,
SSH 免安装出口.

### 实时状态: `GET /api/servers/status[?live=1]`

The 服务器 page cards' probe block. No port is opened on the servers.

(v0.33) **The servers push it.** A server deployed with 状态上报 runs
`sy-agent`, which POSTs a status report to the panel's subscription port
(`POST /sub/agent/report`, see 「Subscription port」; the servers reach the
panel at home through `subscriptionBaseUrl`): every 30 s while nobody
watches, every 3 s while anyone does. The page is **watched** while a
live socket is subscribed to the topic `servers` (and 30 s after the last
one left, so a reload changes nothing), or for 45 s after a
`GET /api/servers/status?live=1` (a lease for clients without the
WebSocket). The panel answers each report with that interval, so a page
being opened is seen by the agents within one 30 s interval.

**SSH is the fallback**, and only while the page is watched: a server with
saved credentials and a trusted host key that sent **no report in the last
90 s** (no 状态上报 deployed, the agent cannot reach the address) gets one
streaming SSH session (`sshViaId` respected, like
the usage pull) running a POSIX sh loop (`relay.StatusScript`, no root,
nothing installed, Linux only) that prints one `key=value` line every 3 s
from `/proc/stat`, `/proc/meminfo`, `df -P -k /`, `/proc/net/dev` (without
`lo`, `docker*`, `veth*`, `br-*`, `virbr*`, `tun*`, `sy-*`),
`/proc/uptime`, `/proc/loadavg` (the agent reports the same numbers). The
session stops as soon as the server's reports arrive (within ~2 s), and
when nobody watches any more: nobody watching = **no SSH sessions at
all** (v0.33's always-on sessions are gone). A broken session reconnects
after 5 s, doubling to 60 s; a session with no line for 15 s is treated as
dead (the whole connection is closed and redialled). A refused login (wrong password or
key, key passphrase, host key changed, not Linux) is not retried for 15 min,
not even by a restart of switchyard (the refusal is kept in the database,
kv `status_refused`, so a crash loop or restarts by hand do not log in
again), so the panel is not banned by fail2ban / faillock; editing the
login retries at once. Samples are kept in
memory only (not across a restart; SSH samples are dropped when host,
port, user, login or host key change, reports when reporting is switched
off or the host changes). For 90 s after the panel starts, a server
deployed with 状态上报 that has not reported yet is not `waiting` and gets
no SSH fallback: its report is on its way (the agents come back within
their 30 s interval, or their 60 s backoff while the panel was down). When both exist the newer of the last report and the last SSH sample
is shown (`source`). The page subscribes to the live topics `servers` and
`serverPing` (see 实时推送); this GET is their HTTP fallback (poll every
3 s with `?live=1` while the page is visible, one request serves both).

```json
{"servers": {"3": {"online": true, "at": "2026-12-04T10:00:03Z", "cpu": 12.5,
  "memUsed": 7945000000, "memTotal": 33101234176, "diskUsed": 7944916992,
  "diskTotal": 105088483328, "rxTotal": 123456789, "txTotal": 98765432,
  "rxRate": 48701, "txRate": 1200, "uptime": 527571, "load1": 0.08,
  "load5": 0.04, "load15": 0.01, "os": "ubuntu", "arch": "amd64",
  "source": "agent", "agent": "0.33.0", "report": "ok"}},
 "ping": {"3": {"kind": "relay", "port": 32001, "every": 1800, "window": 86400, "ms": 58, "loss": 0,
  "nextAt": "2026-12-04T10:30:00Z",
  "rounds": [{"at": "2026-12-04T09:30:00Z", "ms": 61, "sent": 3, "lost": 0},
             {"at": "2026-12-04T09:41:12Z", "ms": 60, "sent": 3, "lost": 0, "manual": true},
             {"at": "2026-12-04T10:00:00Z", "ms": 58, "sent": 3, "lost": 0}]},
          "7": {"kind": "via", "port": 26727, "viaRelayId": 3, "viaRelayName": "搬瓦工美国加州",
  "every": 1800, "window": 86400, "ms": 371, "loss": 0, "nextAt": "2026-12-04T10:30:00Z", "measuring": true,
  "rounds": [{"at": "2026-12-04T10:00:00Z", "ms": 371, "sent": 3, "lost": 0, "relayMs": 62}]}}}
```

- Keys are server ids. A server is **absent** when no live data can exist:
  disabled, or neither deployed with 状态上报 nor an SSH login (saved
  credentials and a trusted host key).
- `online`: an SSH sample in the last 10 s, or a report within twice the
  interval it was answered with plus 5 s (3 s → 11 s while watched, 30 s →
  65 s otherwise). `at`: when the panel received the shown sample (the
  panel's clock, never the server's), `null` = none yet.
- `connecting` (omitted when false): no sample yet (or the last one is
  stale) but an SSH session is starting or about to (the page was just
  opened, the login was edited); show 「连接中」, not 离线. Not set while a
  refused login waits, nor while nobody watches.
- `error`: the last SSH connection error (Chinese, e.g. 「登录失败：用户名或密码/私钥不正确」,
  「不是 Linux 系统，无法显示实时状态」); omitted while online.
- `source` (v0.33, omitted while there is no sample): `"agent"` = the shown
  sample came from the server's report, `"ssh"` = from the SSH fallback.
- `agent` (v0.33, omitted when none): the `sy-agent` version of the last
  report.
- `report` (v0.33, always present): `"ok"` = a report arrived within 90 s
  (or the panel started less than 90 s ago and none arrived yet);
  `"waiting"` = deployed with 状态上报 but nothing within 90 s (the server
  cannot reach `subscriptionBaseUrl`? the reverse proxy does not forward
  `/sub/agent/report`?); `"none"` = not deployed with 状态上报 (deploy again
  to switch it on); `"off"` = not deployed with 状态上报 and a deploy would
  not switch it on: `subscriptionBaseUrl` is empty, invalid or plain
  `http` to a public host. `reportWhy` (only with `"off"`) says in Chinese
  what to fix in 设置 first.
- An agent sample stays `online` longer by the time the agent may spend
  dialling the probes it was handed with the answer (see `kind: "via"`
  below): ⌈n / 4⌉ × 6.6 s for n probes.
- Units: `cpu` percent busy over the last interval; `mem*`, `disk*` (of
  `/`), `rxTotal` / `txTotal` (since boot) bytes; `rxRate` / `txRate`
  bytes/s, 0 while offline and across a reboot; `uptime` seconds (while
  online it includes the time since the sample); `memUsed` = MemTotal −
  MemAvailable (MemFree+Buffers+Cached on old kernels).
- `os` (os_id of /etc/os-release) and `arch` (amd64 / arm64, else
  `uname -m`) as seen live, omitted when unknown; a server that was never
  deployed has no saved `os` / `arch`.
- `load1`, `load5`, `load15` (v0.31: `load5` / `load15` added): the load
  averages of `/proc/loadavg`; 0 when unknown.
- The login runs no privilege check (no `id -u` / `sudo`): any account
  works, root or sudo are not needed.

#### `ping`: 从家里到这台服务器 (v0.31)

Home → server latency and packet loss, measured by the panel itself (it
runs at home, on the gateway) as the **TCP connect time** (SYN → SYN/ACK).
The panel's own traffic never enters the gateway TUN, so these connects go
direct from home, never through a proxy. Nothing runs on the servers.

`ping` is always present (`{}` when empty), keyed by server id, for every
**enabled** server with an address (`serverAddress`, else `host`),
whether or not SSH credentials are saved. Disabled and address-less
servers are absent. What is dialled, first match wins:

0. `kind: "via"` (v0.31.2): an exit (at least one inbound) with a 主中转
   (`viaRelayId` set) is measured the way its traffic goes, **home → relay → exit**, and never
   directly from home (such an exit is often not reachable from there at
   all).
   **(v0.33) Through the relay's 状态上报程序**, when the relay is deployed
   with 状态上报 and reported within 90 s: the exits' targets (address and
   public port as below) go out with the answer to the relay's next report
   (`probe`), its `sy-agent` dials each (TCP connect only, up to 3
   attempts, 2 s timeout, 300 ms apart, median of the answered ones; a
   refusal counts as answered) and reports the results at once; meanwhile
   the panel measures home → relay itself, like `kind: "relay"` (TCP
   connect to the relay's public relay port, 3 attempts). The round is
   `ms` = home → relay + relay → exit, `relayMs` = home → relay, `sent` /
   `lost` / `error` the agent's (its codes mapped to the texts below). The
   results are waited for the relay's report interval + 15 s (at most
   45 s: 3 s + 15 s while the page is watched) plus the longest the agent
   may spend dialling them (⌈exits / 4⌉ × 6.6 s); none by then = a skipped
   round (`sent: 0`) 「中转机这一轮没回报结果」. The relay port not answering
   from home: `sent: 1, lost: 1` 「中转机没有应答（家里到中转这一段不通）」.
   **Otherwise (the fallback)** over the SSH connection the 实时状态 session keeps to the relay
   (no new login, nothing runs on the relay), the relay opens a TCP
   connection to the exit (SSH `direct-tcpip`, like `ssh -W`) at the
   exit's address (`serverAddress`, else `host`; a host name is resolved
   by the relay) : the public port of its first TCP inbound, the place the
   relay's forwarding points at. The time of one attempt is from the
   channel-open request to its confirmation = home → relay round trip +
   the relay's TCP connect to the exit, **including the relay's lookup of
   a host name** (sshd resolves it on every open, and may pick another IP
   family than sing-box's domain strategy); the channel is closed at once.
   Once per relay per round, up to 3 `keepalive@openssh.com` requests on
   the same connection are timed one after the other: the home → relay leg
   (`relayMs`, shared by every exit behind that relay; rounds that overlap
   — a scheduled one and 立即测, two 立即测 — share one measurement, and
   one taken less than 5 s ago on the same connection is reused, so the
   keepalives never queue behind each other's). It is the leg of
   the SSH connection: when the relay's SSH goes through another server
   (`sshViaId`) or uses another address than its nodes, both the leg and
   the total include that path. Extra relays (`viaExtraIds`) are not
   measured. (v0.33) Such a session exists only while the 服务器 page is
   watched and the relay sends no reports; without one the round is
   skipped: 「中转机还没装状态上报程序，重新部署中转机后就能测」 (no 状态上报
   deployed), 「中转机没开状态上报：先在设置里填好订阅的公网地址（https），再重新部署中转机就能测」
   (none deployed and `subscriptionBaseUrl` would not allow it) or
   「中转机上的状态上报程序最近没有上报（连不上订阅地址？），这一轮没测」 (also at once,
   without waiting for a session, when the relay has no SSH login).
   A server that is also a deployed relay (relay role,
   `listenPort` > 0) keeps `kind: "relay"` (its relay port is what chains
   through it dial), and a server without inbounds is no exit: rules 1–4
   apply to both whatever `viaRelayId` says. Requirements, else `kind: "none"` with `error` (and
   `viaRelayId` / `viaRelayName`): the relay exists, is enabled, deployed
   with the relay role, is deployed with 状态上报 (v0.33) or has saved SSH
   credentials and a trusted host key; the exit is deployed and has a TCP
   inbound. The private-address rule of
   4. does not apply (the relay dials the address, not home). Exits
   without a 主中转 are unchanged.
1. `kind: "relay"`: a deployed relay (relay role, `listenPort` > 0,
   `deployedAt` set) → the address above : the public relay port (NAT
   mapping honoured). This is the port home devices dial via this relay.
2. `kind: "inbound"`: a deployed server with a TCP exit protocol → the
   first TCP inbound in `inbounds` order (UDP-only protocols such as
   hysteria2 / tuic are skipped), public port.
3. `kind: "ssh"`: otherwise, when SSH does not go through another server
   (`sshViaId` null) → `host : sshPort`. Only **one** attempt per round,
   and the probe sends the identification line `SSH-2.0-SwitchyardPing\r\n`
   and reads the server's before closing, so sshd logs a plain preauth close
   rather than 「Did not receive identification string」 (fail2ban's ddos /
   aggressive mode still counts preauth closes, hence one try). SSH is the last
   choice on purpose: thousands of bare connects a day look like scanning to
   fail2ban (ddos / aggressive mode), sshguard and CrowdSec, which could ban
   the gateway and break deploys and 实时状态.
4. `kind: "none"`: nothing can be dialled from home; `error` says why:
   UDP-only and SSH goes through another server; not deployed yet and SSH
   goes through another server; or SSH goes through another server and the
   address (`serverAddress`, else `host`) is a private, CGNAT
   (100.64.0.0/10), link-local or loopback IP literal. Such an address is
   only reachable through that server; from home it would be some other
   machine (a refusal there would look healthy) or nothing (100% loss), so
   it is never dialled, whatever the kind would have been.

Schedule (v0.33): one round every **30 min** (setting below: 30 or 60 min),
in the background whether the page is open or not; the first one ~20 s
after the panel starts (the relays' first reports arrive meanwhile), unless the
newest stored scheduled round is younger than the interval, then the
schedule goes on from it. 立即测 (`POST /api/servers/ping`) adds manual
rounds. 3 attempts per round (ssh: 1), 300 ms apart,
2 s timeout per attempt, at most 8 servers at once; a host name is resolved
once per round (first IPv4, else IPv6; not part of the time). `via`: the
keepalive and the channel open have 2 s each; the exits behind one relay
are queued per relay: at most 2 channels through one relay at once (across
overlapping rounds), and an
exit holds one of the 8 shared slots only while it dials (waiting for the
relay never delays the other servers). When the relay's session is still
connecting (the panel just started) the relay's exits wait up to 8 s
for it, once per round; without a live session their rounds are
**skipped** (`sent: 0`, `error` 「到中转机的 SSH 连接还没建立，这一轮没测」 or
「这一轮没测，连不上中转机：<the session's error>」), never dialled from home.
The first timeout ends an exit's round (`sent` = the attempts made, 1–3):
the relay's sshd keeps a timed-out open pending until its own connect
gives up (minutes), and at most 12 such pending opens per relay are
allowed (beyond that a round is skipped:
「中转机上还有好几个之前的测试连接没结束（出口一直不回应），这一轮没测」).
When the session ends during a round (a restart or a reconnect closed the
connection), the attempts it broke are not counted; with none left the
round is skipped (「到中转机的 SSH 连接刚断开（正在重连），这一轮没测」). Every
round of the last 24 h (scheduled and manual) is kept, in memory and in
SQLite (table `server_ping_rounds`, migration 30: a restart keeps them);
rows older than 25 h and rows of deleted servers are removed every round.
A store write that fails keeps the round in memory. A new target (kind,
address or port changed) starts over (memory and database).

- `kind`, `port` (the dialled public port; omitted for `none`), `every`
  (seconds between scheduled rounds: 1800 or 3600), `window` (seconds of
  history in `rounds`: 86400).
- `nextAt` (v0.33): RFC 3339 UTC time of the next scheduled round; omitted
  for `none` (and in the first moment after start).
- `measuring` (v0.33, omitted when false): a round for this server is in
  flight (scheduled or manual).
- `viaRelayId`, `viaRelayName` (v0.31.2, omitted otherwise): `kind: "via"`
  the 主中转 measured through; `kind: "none"` the 主中转 that is why nothing
  is measured (`viaRelayName` omitted when it no longer exists).
- `ms`: the **last** round's median of the answered attempts, integer ≥ 1;
  `null` when the last round got no answer or there is no round yet.
- `loss`: percent with one decimal, Σ`lost` / Σ`sent` × 100 over the
  returned `rounds`; `null` when `rounds` is empty or every round was
  skipped (Σ`sent` = 0).
- `rounds`: oldest first, every round of the last `window` (scheduled and
  manual; at most one manual round per server per 10 s); always an array.
  Each `{at, ms, sent, lost, error?, relayMs?, manual?}`: `manual: true`
  for a 立即测 round (omitted otherwise); `at` RFC 3339 UTC (round
  start), `ms` integer or `null` (none answered), `sent` 3 (ssh 1; `via`
  1–3, see above; 0 = the round was skipped, `via` only, `error` says
  why, `ms` null), `lost` 0…`sent`. `relayMs` (`via` only, omitted when
  unknown): median of the relay's keepalives that round, the home → relay
  part of `ms`; relay → exit ≈ `ms` − `relayMs`. Both are medians of
  different requests, so `relayMs` can come out ≥ `ms` on a fast path (the
  UI then shows 「中转到出口 <1 ms」).
- `error` (round and entry; omitted when empty): 「连接超时」, 「连接被重置」,
  「网络不可达」, 「域名解析失败」, 「连接失败」 (anything else), or
  「端口没有程序在监听（网络是通的）」: a refused connection counts as
  **answered** (the path works, its time is used). On the entry: the last
  round's `error`, or the reason of `kind: "none"`. `via` adds
  「中转机没有应答（家里到中转这一段不通）」 (the relay's keepalive got no reply:
  every exit behind it gets `sent: 1, lost: 1`, no channel opened; the UI
  does not count this as the exit being 离线) and, as a skipped round (`sent: 0`, not loss),
  「中转机的 SSH 不允许转发（AllowTcpForwarding），没法经它测」 (the relay's sshd
  refused the channel: administratively prohibited; sshd applies a changed
  `AllowTcpForwarding` only to new logins, so it shows / clears after the
  status session reconnects, e.g. after a restart of the panel or an edit of the relay's login) and the
  skipped-round texts above; the other texts are
  the relay's own connect result (refused at the exit is answered, a
  timeout is lost).
- Colour thresholds are the UI's (Go returns raw numbers).

#### 立即测: `POST /api/servers/ping`

Body `{"ids": [1, 2]}`; missing body, `{}` or `"ids": []` = every server.
Runs one manual round now for those servers and waits for it (at most
30 s), then answers `200 {"ping": {"<id>": <ping entry as above>}}` for the
requested servers that have a `ping` entry (unknown ids, disabled and
address-less servers are ignored). A server measured (manually or on
schedule) less than 10 s ago, or with a round already in flight, is not
dialled again: it shares that round / returns its current entry (with
`measuring: true` when the wait ran out). Manual rounds do not move the
schedule; the round goes on when the request is cancelled. `400` when the
body is not JSON. The topic `serverPing` is pushed at the start and the end.

#### 测延迟间隔: `GET / PUT /api/servers/ping/settings`

`{"everyMin": 30}` (kv `server_ping`; 30 when never set). `PUT` takes
`{"everyMin": 30 | 60}` and answers the same shape; anything else is
`400` 「测延迟的间隔只能是每 30 分钟或每 1 小时（everyMin 30 或 60）」 (missing:
「缺少 everyMin」). A change moves the schedule (next round = the last
scheduled round + the new interval, or now when that is past) and pushes
`serverPing`.

### Endpoints (canonical prefix; `/api/relays/*` are aliases)

| method | path | |
|---|---|---|
| GET | `/api/servers` | `{servers: View[], relays: View[]}` |
| GET | `/api/servers/catalog` | above |
| GET | `/api/servers/status` | 实时状态 + `ping` (v0.31), above; the HTTP fallback of the live topics `servers` / `serverPing` (v0.33: `?live=1` watches the page for 45 s) |
| POST | `/api/servers/ping` | 立即测, above |
| GET / PUT | `/api/servers/ping/settings` | `{everyMin: 30\|60}`, above |
| POST | `/api/servers/probe` | relay probe body + `roleRelay` (false = no relay port), `ports:[{port,tcp,udp}]` (≤64), `realityTargets:[host]` (≤8); response adds `ports:[{port,tcp,udp,busyTcp,busyUdp,ours}]` and `reality:[{host,ok,ms,detail}]` |
| POST | `/api/servers` | 201 `{server, relay, apply}` (`/api/relays` keeps 200) |
| GET | `/api/servers/binaries` | as relays |
| GET | `/api/servers/jobs/{jobId}` · POST `…/cancel` | as relays |
| GET / PUT / DELETE | `/api/servers/{id}` | |
| POST | `/api/servers/{id}/deploy\|uninstall\|test\|suggest\|reality-check` | |
| GET | `/api/nodes/{id}/share` | share links |

**Create** body = the relay body plus
`{"roleRelay":false,"inbounds":[{"catalogId":"vless-reality","port":443},{"protocol":"hysteria2","port":443,"obfs":"salamander"}],"viaRelayId":3,"firewallAuto":true,"exitAllowPrivate":false}`.
Omitted `roleRelay` = true (old clients); valid only with `roleRelay` or at
least one inbound; `listenPort` is refused without the relay role. An
inbound may carry `catalogId` (the preset is applied, the given fields win).
The server fills keys, auto ports and secrets.

**PUT** = relay fields plus optional `roleRelay`, `viaRelayId` (presence
aware: `null` clears), `firewallAuto`, `exitAllowPrivate`, `keepDirect`, `viaExtraIds` (v0.31: absent = keep, `[]` = none; a body with only `viaRelayId` never touches them; `viaRelayId` set to one of them swaps the two, and may not come with `viaExtraIds` → 400 「更换主中转和修改额外中转请分两次保存」; clearing `viaRelayId` needs `viaExtraIds: []` in the same body → otherwise 400 「还有额外中转…」), `exitDns` (`""` = system resolver), `natPorts` (`[]` = normal), `portRange` (`""` = none) and `inbounds`
(the FULL desired list matched by `key`; new entries have no key; `port`
0/absent keeps the stored port). Removing an inbound whose node is used →
409 `inbound_in_use` `{refs}`; switching the relay role off while used →
409 `relay_in_use`. Changing `viaRelayId` re-points the generated nodes and
applies immediately (no redeploy); so do `viaExtraIds` (the relay variants);
protocol changes set `pendingDeploy`.

**Deploy** body = relay deploy body + `regenerate` (new keys for every
inbound after `secrets_lost`). Steps: `connect, system, binary, upload,
material（准备密钥和证书）, config, service, firewall, nodes（生成节点）, verify`.
`system` re-picks busy auto ports (explicit busy port → `port_busy`) and
checks Reality/ShadowTLS targets (warn `reality_target_unreachable`).
`service` installs the unit with `AmbientCapabilities=CAP_NET_BIND_SERVICE`
only when a port is < 1024 and waits ≤15 s for every port. `firewall`
opens the full set and removes recorded rules no longer in it
(`firewallAuto:false` → skipped with the list to open). `nodes` upserts the
generated nodes and applies. `verify` dials every TCP port and runs a Clash
delay test on each generated node (and `relay-N`). Result
`DeployResult.inbounds:[{key,label,port,nodeId,tcpOk,delayMs,error}]`.
Partial success = done/warn 「2/3 个协议可用」.

**Login through another server (v0.27)** `sshViaId` is for a machine this host
cannot reach, or whose name only resolves elsewhere. The panel logs in to that
server with its saved login and opens the connection to `host:sshPort` from
there, so that server resolves the name. Accepted by probe, POST and PUT
(absent = keep, `null`/`0` = directly; changing it alone keeps the saved
credentials and the trusted host key, which are always those of the machine
itself). The server in between needs saved credentials and a confirmed host
key, and is itself logged in to directly (one hop); otherwise 400. Deleting it
is refused (409 `relay_referenced`). There is no fallback to a direct login.
`sshViaId` does not change where the nodes' traffic goes: that is
`viaRelayId`, usually the same server. With both set a deploy does not test
the ports from this host, only the nodes through the relay.

**放行的端口区间 (v0.29)** `portRange` on POST/PUT: parts `a-b` or single
ports separated by `,` `，` `、` `;` or spaces (`~` `:` also work as the
dash), 1-65535, start ≤ end, at most 32 parts, at least one port ≥ 1024;
otherwise 400 `放行的端口区间无效：…`. With a range (not on a NAT machine)
every port the panel picks itself comes from it (≥ 1024, random order):
protocols without a port (a preset's 443 gives way, except ACME), the relay
port (create, role switched on, deploy with `listenPort: 0`, a busy port
re-picked on deploy), the 订阅中转 port and the 转发端口 (kept ones
included; ports kept for removed 转发端口 come last for every one of them);
a shadowtls inner port (loopback only) is taken outside the range while
there is a free port outside it (random 20000-60000 first, then any of
1024-65535), so even `1024-65535` works. Too few free ports → 400 / a deploy
warning and alert naming how many are needed and how many are free in the
range (the relay port and new protocols are named apart: `中转需要 1 个`,
`新协议需要 N 个`). When the range has free ports but every one tried on the
server (up to 128, in batches of 16) is taken by another program, the warning
says so instead of asking for a larger range. A 订阅中转 or 转发端口 outside
the range is moved into it by the next deploy (the relay shows
`pendingDeploy` / is redeployed with the next subscriber change like other
订阅中转 changes; subscriptions follow) — only when the range has a free port:
otherwise it stays where it is and keeps working, and widening the range
later makes the relay pending again. A 订阅中转 or 转发端口 left without a port
by a full range likewise waits for a deploy once the range changes. Ports typed in and the ports of protocols that exist
are not moved: `portsOutsideRange` lists them. When a port inside the range
cannot be reached, the hints and alerts (`sub_relay_blocked`,
`sub_fwd_blocked`, unreachable after deploy) say it is inside the range and
to check the rule allows TCP and UDP.

**NAT machines (v0.21)** `natPorts` non-empty: ports are never random and never
a preset 443. A protocol or relay without a port gets an unused listed one (a
TCP-only and a UDP-only protocol may share a port when none is left); a port
outside the list, too few ports, or the SSH forward (`public == sshPort` or
`local == 22`) → 400. The relay needs a local port ≥ 1024. ACME needs the
forward `443 → 443`. A PUT with a new list moves protocols whose port is no
longer forwarded and sets `pendingDeploy` when the nodes change. The server
listens on local ports; generated nodes, share links, subscriptions, the relay
outbound and `verify` use public ones (`DeployResult.inbounds[].port` is the
public port). `securityGroupPorts` then lists the forwards, e.g.
`外网 30001 → 内网 443（TCP）、外网 30002 → 内网 30002（UDP）`, and a deploy with
`listenPort: 0` takes another listed port.

**Test** returns `{server, relay, tcp, delay, inbounds:[{key,nodeId,delayMs,error}]}`;
the health loop checks the relay port (if any) plus ≤8 generated nodes:
all fine → ready, none → unreachable, partial → ready with
「N/M 个协议可用」.

**reality-check** `{credentials?, targets[]}` → `{ok, results:[{host,ok,ms,error}]}`.

**Uninstall** is unchanged; a plain uninstall keeps the generated nodes
(the server shows 未部署 / `pendingDeploy`), `removeRecord` also deletes
them (refused with `inbound_in_use` while any is referenced).

**Share** `GET /api/nodes/{id}/share` →
`{links:[{kind:"uri",text,warning?}], singbox, qr, warning?}`. Generated
nodes get vless (reality: `security=reality&pbk&sid&fp=chrome&flow&sni`),
vmess (base64 JSON), trojan, ss (SIP002, base64url `method:password`),
hysteria2 (`sni=switchyard.local&insecure=1&pinSHA256=<hex sha256 of the
cert DER>` + obfs), tuic, anytls (TLS), socks5 / http(s) links; self-signed
TLS links carry `insecure=1` and the warning 「分享链接装不下证书指纹…」.
hysteria v1, naive, snell, shadowtls and anytls+reality return `links:[]`
with 「此协议没有通用分享链接，可复制 sing-box 配置」. Imported nodes return
their original link. Every URI parses back through the importer to an
equivalent outbound (test).

### Error codes

| code | status | meaning |
|---|---|---|
| `server_exists` | 409 | another record has the same host + SSH port (`serverId`) |
| `inbound_in_use` | 409 | a generated node to be removed is still referenced (`refs`) |
| `relay_in_use` | 409 | relay role off / delete while nodes or servers go through it |
| `server_managed` | 409 | edit / delete / setRelay of a generated node |
| `direct_twin_in_use` | 409 | v0.30: clearing `viaRelayId` / turning `keepDirect` off would remove a direct twin that is still referenced, 规则方案 included (`refs`) |
| `via_twin_in_use` | 409 | v0.31: taking a relay off `viaExtraIds` (or clearing `viaRelayId` with them) would remove a relay variant that is still referenced, 规则方案 included (`refs`) |
| `not_relay` | 409 | batch setRelay to a record without the relay role |
| `secrets_lost` | 409 (deploy) / job | stored keys cannot be opened; deploy with `regenerate:true` |
| `unreachable_port` | job | service runs, nothing reachable; hint lists the security-group ports |
| `chain_unreachable` | job | direct TCP works but every node fails through `viaRelayId` (relay cannot reach the exit; the hint also names the addresses of the `viaExtraIds` relays, which need to be let in too) |
| `reality_target_unreachable` | warn (system step) | the server cannot reach the camouflage site over TLS 1.3 |

### Migration (user_version 6)

```sql
ALTER TABLE relays ADD COLUMN role_relay INTEGER NOT NULL DEFAULT 1;
ALTER TABLE relays ADD COLUMN inbounds TEXT NOT NULL DEFAULT '[]';
ALTER TABLE relays ADD COLUMN inbound_secrets BLOB;
ALTER TABLE relays ADD COLUMN via_relay_id INTEGER REFERENCES relays(id);
ALTER TABLE relays ADD COLUMN firewall_auto INTEGER NOT NULL DEFAULT 1;
ALTER TABLE relays ADD COLUMN exit_allow_private INTEGER NOT NULL DEFAULT 0;
ALTER TABLE relays ADD COLUMN deployed_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN server_id INTEGER REFERENCES relays(id);
ALTER TABLE nodes ADD COLUMN server_inbound TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN wrapper TEXT NOT NULL DEFAULT '';
CREATE UNIQUE INDEX nodes_server_inbound ON nodes(server_id, server_inbound) WHERE server_id IS NOT NULL;
```
Exit-only records keep a generated ss2022 PSK (NOT NULL `psk`) and
`listen_port = 0`. `scripts/e2e-server.sh` exercises every protocol, the
two modes, coexistence, redeploy, protocol changes, secrets and uninstall
in Docker.

### Deleting a server used by external subscriptions (v0.13)

`DELETE /api/servers/{id}` (and `/api/relays/{id}`, including `?detach=1`) returns **409 `relay_referenced`** while an external subscription uses the server for 下载订阅经由 or 节点经由中转机. The message names the subscriptions, e.g. `服务器 3 仍被引用：被「外部订阅 机场 的下载订阅经由和节点经由中转机」 使用，请先在「外部订阅」里改成直接下载 / 不经过中转`.

Turning off the relay role (PUT /api/servers/{id}) returns 409 `relay_in_use` while an external subscription's `nodesRelayId` points at the server.

## v0.10 订阅、用量工作台、外部订阅

Design: `docs/plan-servers-subscriptions.md`. All routes below need the
session cookie (and the CSRF header) like the rest of `/api/`, except the
subscription port.

### Servers: subscribers, camouflage, statistics, adoption

- `InboundSpec.fallback`: `""` or `"nginx"` (trojan + tcp only). The deploy
  installs nginx and serves a camouflage page on `127.0.0.1:18080`; non-trojan
  TLS visitors are answered by it. Catalog entry `trojan-domain`
  (「Trojan · 自己的域名」): trojan + acme + fallback nginx on 443.
- Every exit inbound carries the owner user `u` plus one user `s<id>` per
  active subscriber that may use the server (shadowsocks and snell inbounds
  cannot carry subscribers and are left out of subscriptions).
- 订阅中转 (v0.28): when nodes of an exit server go through a relay
  (`viaRelayId`), that relay gets a second shadowsocks-2022 inbound (`sub-in`,
  `Relay.subPort`, 0 = never deployed) with one user `r<id>` and key per active
  subscriber. It only reaches the exit addresses that subscriber may use; all
  else is rejected, and its traffic is counted on the exit only. The shared key
  of the relay inbound is never in a subscription. The port is chosen by the
  deploy, kept while nobody needs it, and changed when it is taken; a NAT
  machine without a free port ≥ 1024 is deployed without it. The deploy job's
  result has `subBlocked`; alert `sub_relay_blocked` (ref `server:<id>`, also for
  a missing NAT port) stays until the port is reached (dialled again in
  the background, see 转发端口 below; a missing port only goes with a deploy). A relay is redeployed by itself like an exit
  when its subscribers or the exits behind it change (also one an exit no longer
  goes through, and once after an upgrade to v0.28), not for edits of the relay
  itself. When an exit gets a new port or address, the relay lets the old one
  through as well until the exit is deployed; an old address at a port that is
  still served stays longer, until the exit moves to another `host`. Disabling a
  relay does not take it out of subscriptions.
- 转发端口 (v0.29): for clients that cannot chain (shadowrocket, quanx,
  links) the relay also gets one sing-box `direct` inbound per inbound of each
  enabled, deployed exit behind it that an active subscriber may use (not
  shadowsocks / snell / shadowtls): tag `fwd-<exitId>-<key>`, TCP and UDP,
  `override_address` / `override_port` = the address and public port clients
  dial for that inbound. Its route rule comes before all others. Those clients
  get the exit's node unchanged (credentials, SNI, Reality, pinned
  certificate) but with the relay's address and the forward's public port; when
  the exit's address is a name, an empty TLS `server_name` and the ws /
  httpupgrade / http host keep naming it. The exit still signs the subscriber
  in (statistics, quotas and pausing as before); the relay holds no subscriber
  secret. `Relay.subFwd` (read-only, always an array) lists the forwards of the
  last deploy: `{"exit", "key", "port", "host", "destPort"}`, `port` local, 0 =
  a NAT machine had no free port. Ports are kept across deploys (also when the
  exit moves: the forward follows it; and when a deploy leaves a forward out
  because no active subscriber needs it for a while — a quota pause, an
  expiry, the exit switched off — the record keeps its port, server-side
  only, up to 32 such, and gives it back when it is needed again; other new
  forwards and the NAT pickers take such a port only when nothing else is
  free; uninstalling or another host forgets them), changed when taken, and come from
  `natPorts` on a NAT machine; they are probed, opened in ufw / firewalld and
  listed in `securityGroupPorts` like the 订阅中转. Adding or removing a
  forward, or a new address / port of its exit, redeploys the relay like the
  订阅中转 does; subscriber key changes do not touch the forwards. The deploy
  job's result has `fwdBlocked` (local ports not reachable over TCP); alert
  `sub_fwd_blocked` (ref `server:<id>`) names the ports to open (TCP+UDP) or
  the NAT ports missing, until they are reached.
- Closed ports re-checked: the panel dials the 订阅中转 / 转发端口 of an
  open `sub_relay_blocked` / `sub_fwd_blocked` alert again by itself, the way
  the deploy does (address and public port, TCP, 5 s, at most 8 at a time):
  every minute during the first hour after the alert was raised or a deploy
  judged the ports, then every 10 minutes. All reachable clears the alert;
  otherwise its message is updated to name only the ports still closed. Only
  what the last deploy put on the server is dialled: nothing while a job of
  that server runs (the deploy decides), when it is not deployed / its last
  deploy failed / it moved to another `host`, or for a forward or 订阅中转
  that had no free port (another deploy with more ports is what helps there).
  The alert of a deleted server is cleared. The messages say that it is
  confirmed by itself and no 重新部署 is needed ("一分钟内", "十分钟内" from
  the first check of the slow phase on; after a restart the hour counts from
  the later of the alert's creation and the server's `deployedAt`). An alert
  that is not dialled (last deploy failed or cancelled, moved, no free port)
  has that sentence replaced by "放行后点「重新部署」，这条提醒就会消失。".
- `pendingDeploy` also becomes true when the subscriber set or the statistics
  switch changed. After subscriber changes Switchyard redeploys by itself every
  server that is enabled and has saved SSH credentials, a trusted host key and
  a previous deploy (a disabled relay, too, while subscribers go through it); others stay pending and are deployed once they meet this
  (or with 「立即部署」). A change made while a deploy runs is followed by
  another deploy. A failed one is retried after 2 min, doubling up to 6 h; a
  new subscriber change or a restart of Switchyard retries at once. Servers
  that only have edits of the owner are never deployed by themselves, and
  neither is a server after an uninstall that failed or was canceled:
  `push_failed` says so until it is uninstalled or deployed by hand. Waiting
  servers are not part of backups: after a restore they only show
  `pendingDeploy`.
- New deploy steps (present only when they apply): `legacy` 接管旧安装 (after
  connect), `camouflage` 伪装站 (before config), `agent` 用量采集 (after
  firewall; never fatal). Use the job's `steps` list as before.
- (v0.33) The `agent` step runs for **every** deployed server, exits and
  relay-only servers, titled 「状态上报」 (「状态上报和用量采集」 when
  statistics are on), never fatal. It needs `subscriptionBaseUrl` set and
  `https` (plain `http` only to a private / LAN / CGNAT IP: the token is
  never sent in clear over the internet); otherwise it is a warning
  「先在设置里填订阅的公网地址（https）才能用状态上报，现在打开页面时用 SSH 获取」
  (or why the address is unusable, e.g. plain `http` to a public host), the
  agent is taken off a relay-only server (an exit with statistics keeps
  usage collection only), the stored token hash is cleared, and the status
  keeps coming over SSH while the page is open. Otherwise it writes
  `/etc/switchyard-relay/report.json` (root:sy-relay 0640,
  `{"url": "<base>/sub/agent/report", "token": "<64 hex>"}`, a fresh
  random token per deploy, only ever over stdin), installs / updates
  `sy-agent`, writes `switchyard-agent.service` (with or without the
  usage-collection flags) and restarts it, then waits up to 15 s for the
  first report: none → warning 「服务器上的上报程序连不上 <url>（<journal
  tail>），打开页面时会改用 SSH 获取状态」. The panel stores only the token's
  sha256: from the moment `report.json` with the new token is on the server
  the new token is accepted next to the stored one (the restarted agent's
  first report must not be refused), and its hash replaces the stored one
  once the agent was restarted with it. A step that fails before that
  keeps the old hash (an agent still running there has the old token). A
  takeover (`adoptLegacy`) that is rolled back after this step clears the
  hash (the server's files from before come back, `switchyard-agent.service`
  included). Changing a server's `host` clears the hash too: the old
  machine's token never reports for the new one. Statistics off keeps the
  agent (reporting only); uninstalling removes it and clears the hash.
- `POST /api/servers/{id}/deploy` body adds `adoptLegacy: bool`.
- `GET /api/server-extras` → `{"<serverId>": {trafficQuotaGb, trafficResetDay, statsEnabled, trafficMode, warnPercents}}`
  (defaults when absent: 0, 1, true, `"both"`, `[80,95]`).
- `PUT /api/server-extras/{id}` body `{trafficQuotaGb?, trafficResetDay? (1-28), statsEnabled?, trafficMode?, warnPercents?}` → the extras.
  v0.16: `trafficMode` is `"both"` (入站+出站合计) | `"out"` (仅出站, e.g. Google
  Cloud bills egress only) | `"in"` (仅入站), else 400 `计费方式无效`.
  `warnPercents` are 0–4 unique integers 1..99, stored ascending, else 400
  `提醒阈值只能是 1-99 的整数，最多 4 个`; `[]` keeps only the 100 % and the
  projection alerts. Saving re-evaluates the `server_quota` alert at once.
  See 「流量统计 / 流量额度」.
  Turning statistics on/off makes the server pending (agent installed /
  removed on the next deploy).
- `POST /api/servers/{id}/adopt` body `{credentials?, apply: bool, acmeEmail?, removeDownload?}`:
  runs `detect_legacy.sh` over SSH. Response
  `{legacy: {kind, domain, port, passwordCount, certNotAfter, service, owner, details, downloadDir?}, adoptable: bool}`.
  `kind`: A1 A2 (trojan-gfw), A3 (trojan-quickstart), A4 (Xray script), S
  (standalone new layout), M (managed), none, unknown. v0.28: an old service
  still running next to a service of this panel is reported with its own kind
  (and `owner` set), so it can be taken over too. With `apply:true` (and
  `acmeEmail`, required for ACME) it also adds/updates a `trojan-domain`
  inbound on 443 with the detected domain and creates one subscriber
  「旧客户端（<server>）」 (or 「旧客户端 N（…）」) per old password, limited to this
  server, keeping the old password: response adds `created: [names]`,
  `inboundKey`, `existing` (passwords that already had a subscriber), `moved`
  (v0.28, `["<protocol> → <port>"]`: other protocols planned on TCP 443 that got
  another port; refused when the server is deployed and the old service is not on
  443, because the protocol there is in use). `downloadDir` is the public directory of the old script, whose
  packages hold the password; with `removeDownload: true` it is moved to
  `/var/backups/trojan-download-<ts>/` (`downloadRemoved` / `downloadError`).
- Then call deploy with `adoptLegacy: true` (order since v0.28):
  1. The old install is backed up (`/var/backups/trojan-adopt-<ts>.tgz`) and
     everything slow (download, upload, nginx, config) happens while the old
     service runs. The port check accepts it as the owner of the port.
  2. The old certificate is reused when it fits the domain and key and is valid
     for at least 3 more days; else sing-box requests one.
  3. The old service is stopped right before ours starts.
  4. The job goes on only when the server itself sees a currently valid
     certificate for the domain on 127.0.0.1:443 (waits up to 90 s), else it
     fails with code `acme_failed` and the cause in `error` / `hint`.
  5. After that the old service is disabled; at the end of the job its acme.sh /
     cert-renew jobs are stopped too (programs, certificates and the cron job of acme.sh stay).

  Every failure, a canceled job included, brings the old service back (also a
  previous Switchyard config and service next to it). If the panel loses the
  server before step 5, the server does this itself after 3 minutes (also after a
  reboot). Any other job of the server in between restores the old service
  first: a deploy then fails with that message, an uninstall goes on. A deploy
  without `adoptLegacy` that finds the old service on 443 fails with `port_busy`
  and names 接管旧安装. A port that
  only the panel cannot reach is a warning of the `verify` step.
- The camouflage site needs `/etc/nginx/conf.d/switchyard-camouflage.conf`. When
  `nginx.conf` does not load it, one `include` line marked `# added by
  Switchyard` is added inside `http{}` (copy: `nginx.conf.before-switchyard`),
  checked with `nginx -t` and removed by an uninstall or a failed takeover.
- `POST /api/servers/legacy` (v0.28) body `{host, sshPort?, sshUser?, authType?,
  credentials, hostKeyFingerprint, sshViaId?}`: the same detection for a machine
  without a record (添加服务器, after `/api/servers/probe` gave the fingerprint).
  Response `{legacy, adoptable}`. Nothing is stored.

### Subscribers

`Subscriber` (view):

| field | type | notes |
|---|---|---|
| `id`, `name`, `note` | | name 1-64 runes, unique |
| `ruleProfileId` | int\|null | |
| `ruleProfileName` | string | |
| `enabled` | bool | |
| `expiresAt` | RFC3339\|null | |
| `quotaBytes` | int | 0 = unlimited |
| `quotaResetDay` | int | 0 = never (usage adds up from `periodStart`), 1-28 |
| `periodStart` | RFC3339 | start of the current quota period |
| `pausedReason` | `""`\|`quota`\|`expired` | set automatically; servers drop the user |
| `active` | bool | enabled, not paused, not expired |
| `includeExternal` | bool | default false: external nodes/rules are added to this user's subscription |
| `allServers` | bool | 全部服务器 (later ones too); wins over `pickNodes` |
| `pickNodes` | bool | v0.31 选择节点 (only when `allServers` is false; always false otherwise): the user gets exactly `nodeIds` |
| `serverIds` | int[] | 选择服务器: the chosen servers. With `pickNodes`: read-only, the servers of the chosen nodes (ascending); input ignored. `[]` with `allServers` |
| `nodeIds` | int[] | v0.31: with `pickNodes`, the chosen generated nodes of 我的服务器 (ascending, unique; a node, its `· 经 X` and `· 直连` nodes are separate choices; a deleted node leaves the list by itself, with no error or event); `[]` otherwise. A chosen `· 经 X` / `· 直连` node whose node is not chosen comes on its own (also in 自动选择 and its server group); a lone `· 经 X` node is left out until its relay can carry it (or has its 转发端口), never direct. The user has an account on the servers of these nodes and a 订阅中转 key only on the relays they go through. New protocols and extra relays added later are not added to the list |
| `ipv6Proxy` | bool | v0.29 「我的网络有 IPv6（IPv6 也走代理）」, default false. On: the Clash subscription has no `tun.route-address` (all of IPv6 goes into the TUN and through the rules; `dns.ipv6` stays false) and Shadowrocket gets `ipv6 = true`. Off: IPv6 stays outside the TUN (only the fake-ip range `fdfe:dcba:9877::/64`), so on a network with real IPv6 an app that gets an IPv6 address without our DNS goes out directly. sing-box, Quantumult X and links are the same either way (the sing-box subscription always has the TUN address `fdfe:dcba:9876::1/126` and, as `route.rules[0]` before `sniff`, `{"type":"logical","mode":"and","rules":[{"inbound":["tun-in"]},{"ip_version":6},{"port":53,"invert":true},{"ip_is_private":true,"invert":true}],"action":"reject","no_drop":true}`: public IPv6 is refused at connect time, apps fall back to IPv4 through the proxy, nothing goes around it). Turn it on only where the network has IPv6 and the nodes can reach IPv6: otherwise IPv6 connections are accepted by the TUN and then closed (mihomo completes the handshake before it dials) |
| `periodUp`, `periodDown` | int | bytes in the current period, however long it is (counted from the hour of `periodStart`) |
| `serverCount` | int | exit servers the user may use (`pickNodes`: those with at least one chosen node) |
| `externalNodeCount` | int | read-only: external-subscription nodes this user actually receives (enabled subscription, enabled node, not removed upstream); 0 when `includeExternal` is false or there are none |
| `viaNodeCount` | int | v0.28, read-only: own nodes of this subscription that go through a relay |
| `viaPending` | string[] | v0.28, read-only: names of their relays whose 订阅中转 is missing or waits for a deploy |
| `viaNoPort` | string[] | v0.28, read-only: those that are NAT machines without a free port for it (add one in `natPorts`, then deploy) |
| `viaDirect` | object | v0.28, read-only: `{"clash": n, "singbox": n}`: how many of `viaNodeCount` stay direct in that client, because it looks up the host name of these protocols itself and the relay has no 转发端口 for them yet (absent = 0) |
| `viaFwdReady` | number | v0.29, read-only: how many of `viaNodeCount` shadowrocket / quanx / links dial at a 转发端口 of the relay |
| `viaFwdPending` | string[] | v0.29, read-only: relays that have not got the 转发端口 of some of them (deploy the relay); never for a subscriber who is not active (the forwards come back, with their ports, when they are) |
| `viaFwdNoPort` | string[] | v0.29, read-only: NAT relays without a free port for some of them (add ports in `natPorts`, then deploy) |
| `viaKeepDirect` | number | v0.29, read-only: how many of `viaNodeCount` also come as a direct twin `"<node> · 直连"` (the exit's `keepDirect`); not a fallback, no warning |
| `viaKeepDirectFwd` | number | v0.29, read-only: those of `viaKeepDirect` that clients without chains (Quantumult X, Shadowrocket, links) get too: they list a twin only next to a node at a 转发端口 (never for ShadowTLS) |
| `viaAltNodes` | number | v0.31, read-only: how many more nodes this subscriber gets by way of the exits' extra relays (`"<node> · 经 <relay>"`, one per extra relay and multi-user protocol; chosen by hand only; not counted in `viaNodeCount`) |
| `viaAltPending` | string[] | v0.31, read-only: extra relays whose 订阅中转 is missing or waits for a deploy. Clash and sing-box leave their nodes out until it (never direct); an extra relay whose last deploy did not let anybody through to that exit yet is not chained through even while it is pending. Kept apart from `viaPending` / `viaNoPort` (main relays, whose nodes go direct meanwhile); a relay that is also the main relay of one of these exits is listed there only |
| `viaAltNoPort` | string[] | v0.31, read-only: extra relays that are NAT machines (or have a full 放行的端口区间) without a free port for the 订阅中转 |
| `viaAltFwdMissing` | string[] | v0.31, read-only: extra relays that have not got the 转发端口 of some of those yet: Quantumult X, Shadowrocket and links leave those nodes out until the relay is deployed (never for a subscriber who is not active, nor for ShadowTLS) |
| `viaAltFwdNoPort` | string[] | v0.31, read-only: extra relays without a free port for some of those 转发端口 (a deploy alone does not help: add NAT ports or widen the range). Relays in `viaFwdPending` / `viaFwdNoPort` are not repeated in the two `viaAltFwd*` lists |

With `pickNodes` (v0.31) the counters above count chosen nodes only:
`viaNodeCount` / `viaFwd*` / `viaDirect` the chosen nodes, `viaKeepDirect*`
those whose `· 直连` node is chosen too, `viaAlt*` the chosen `· 经 X` nodes
(and only the extra relays that have one). For other subscribers they are
unchanged.
| `token` | string | |
| `urls` | object | `auto` (by User-Agent), `clash`, `shadowrocket`, `quanx`, `singbox`, `links` |
| `lastFetchAt`, `lastFetchUa`, `lastFetchIp` | | |

- `GET /api/subscribers` → `Subscriber[]`; `GET /api/subscribers/{id}` → `Subscriber`.
- `POST /api/subscribers` body: any of `{name, note, ruleProfileId (0 = none), enabled, expiresAt ("" = never), quotaBytes, quotaResetDay, includeExternal, allServers, serverIds, pickNodes, nodeIds, ipv6Proxy}` → 201 `Subscriber`. Without `ruleProfileId` the first profile is used (「默认（国内直连）」 is created when there is none). New subscribers default to `allServers: true, pickNodes: false`.
  Precedence (v0.31): `allServers: true` wins (`pickNodes` false, both lists cleared); otherwise `pickNodes` picks nodes (`nodeIds`, required) or servers (`serverIds`; `nodeIds` cleared); absent fields keep their stored values (so a client that only sends `allServers` / `serverIds` never moves a 选择节点 user to 选择服务器). `nodeIds` are sorted and deduplicated. Problems (400 `订阅用户无效`): `请至少选一个节点，或者改选「全部服务器」`, `最多选 1000 个节点`, `节点编号无效` (an id ≤ 0), `选中的节点有 N 个已经不在了，或者不是「我的服务器」的节点，请刷新页面后重新选择` (unknown ids, imported / manual / external nodes). The empty-list problem is only raised when the request sets `pickNodes` or `nodeIds` (or creates the user): a 选择节点 user whose chosen nodes have all been removed since (server deleted, 保留直连 off, extra relay removed) can still be updated with other fields, e.g. `{"enabled": false}`. Any generated node id is accepted, direct twins and relay variants included (a Shadowsocks / Snell one simply gives nothing).
- `PUT /api/subscribers/{id}` same body (partial) → `Subscriber`. Raising the
  quota / moving the expiry resumes a paused user.
- `DELETE /api/subscribers/{id}` → 204.
- `POST /api/subscribers/{id}/token` → new token (old URLs stop working) → `Subscriber`.
- `POST /api/subscribers/{id}/password` → new credentials on every server (redeploy) → `Subscriber`.
- `POST /api/subscribers/{id}/renew` body `{days?, addBytes?, resetUsage?}` → resumes → `Subscriber`.
- `GET /api/subscribers/{id}/preview?target=clash|shadowrocket|quanx|singbox|links` →
  `{target, contentType, body, warnings: [{target, layer, index, proxy, message}], proxies, rules}`.
  `layer`: `profile`, `global`, `external:<id>` (`index` 0-based) or `""`.

### Rule profiles

`RuleProfile`: `{id, name, inheritGlobal, excludeGlobal, finalTarget, rules: [{id, enabled, match: RuleMatch, target, note}], groups: ProfileGroup[], geoipNoResolve, createdAt, updatedAt}`.
v0.32 adds the read-only `ownerDeviceId` (int | null), `ownerDeviceName?`,
`copiedFromId` (int | null), `copiedFromName?` and `copiedAt?` of a
device-private copy (see "Device-private rule profiles (v0.32)"); `null`
owner = a shared profile. They are never set from a POST / PUT body; an
`ownerDeviceId` in a PUT body is only checked (a different owner than the
stored one, or one on a shared profile → 409 `profile_replaced`).

`geoipNoResolve` (v0.19, 防 DNS 泄露, boolean, default `false`; absent in a
PUT = `false`): GEOIP rules are rendered as `GEOIP,<CC>,<policy>,no-resolve`
in Clash and Shadowrocket, so clients never resolve a domain locally just to
test GEOIP (the domain would otherwise go to the client's local DNS —
doh.pub / alidns for Clash, the system resolver for Shadowrocket). Inside a
logical rule (AND/OR/NOT) the option is dropped, as for IP-CIDR. Quantumult
X has no `no-resolve`; since v0.26 its config gets `HOST-KEYWORD,., <final>`
after the domain rules instead, so a domain never reaches an IP rule.
Trade-off: a domestic site no earlier domain rule recognises may take the
proxy. Existing profiles stay off; the default profile created for the first
subscriber (「默认（国内直连）」) and new profiles made in the UI start on.
Targets: `proxy` (节点选择), `auto` (自动选择), `direct`, `block`, `drop`,
`server:<id>`, `ext:<id>`, `group:<id>` (v0.17: a custom group of this
profile, see below). `finalTarget` `""` = the first external
subscription's MATCH, else `proxy`. Order in every subscription: profile
rules → global rules (when `inheritGlobal`; their outbounds are mapped:
nodes of a server → `server:<id>`, external nodes → `ext:<id>`, other nodes →
`proxy`) → each external subscription's rules (list order) → final.

- `GET /api/rule-profiles` → `RuleProfile[]` (v0.32: shared ones and device-private copies; `?shared=1` → shared ones only)
- `POST /api/rule-profiles` / `PUT /api/rule-profiles/{id}` body `RuleProfile` (without ids) → the profile (201 / 200); `problems` on 400.
  v0.20: a PUT also carries `apply` (ApplyResult) when devices use the profile.
- `DELETE /api/rule-profiles/{id}` → 204 (subscribers fall back to none); v0.20:
  409 `{"code": "rule_profile_in_use", "devices": [names]}` while a device uses it.

### Rule profiles on devices (v0.20)

`Device.ruleProfileId` (int | null). `POST` / `PUT /api/devices` body
`ruleProfileId`: `0` = none, absent / null = none on create, kept on update;
an unknown id is a 400. The profile's rules form the layer `profile`:
前置 global → device → **profile** → node → 后置 global → external → default.
`finalTarget`, `inheritGlobal`, `excludeGlobal` and `geoipNoResolve` are not
used on devices.

Targets are resolved per device (`model.ResolveTarget`) to an outbound plus
ordered `backups` (at most 8):

- `direct` / `block` / `drop`: the same.
- `proxy` / `auto`: the device's `defaultOutbound` and `backupOutbounds`.
- `server:<id>` / `ext:<id>`: the enabled nodes of it (own server nodes, then
  added nodes, then external ones, each by id), the device's default first
  when it is one of them.
- `group:<id>`: `fallback` = the members in order; `url-test` /
  `load-balance` = the members with `fastest: true`; `select` = the first
  member that has a node. `include` / `exclude` match every node's name.
  `direct` / `block` inside a group counts only when it comes first in a
  `fallback` / `select` group or when the group has no node.
- Only disabled nodes left: they are used (as for any other reference). No
  node at all: `block`, with `unresolved: true`.

Effective rules of the layer carry `source: {profileId, profileName}`,
`target` (the profile's own target), `unresolved` and, in `rule`, `fastest`;
explain / simulate results carry `target` and `fastest`. A `fastest` list
compiles to a selector tagged `fo-fast-…`; in `GET /api/failover` it has
`fastest: true` and `key` = `"fast:" + members.join(",")`. The controller
picks the lowest latency, leaving a working member only for one at least
50 ms and 30% faster in 3 rounds in a row.

Config check kinds: `profile_unresolved` (danger), `profile_proxy_direct`
(warn: a proxy target that is a direct connection on this device; not for a
`select` / `fallback` group with `direct` as its first member). Deleting
a user rule set that a profile references is a 409 `rule_set_in_use`.

#### Custom groups (自定义分组, v0.17)

`ProfileGroup`: `{id, name, kind, members: string[], include: string[], exclude: string[]}`
(`groups` and the three lists are always arrays, never `null`). The order
of `groups` is the order the clients show them: 节点选择, 自动选择, then
the custom groups, then the automatic per-server (`server:<id>` rule
targets) and per-external-subscription groups.

- `id` > 0 (at most 2^40, v0.17), unique within the profile; rules and
  `finalTarget` point at a group with `group:<id>`. Groups sent with `id: 0` (or without `id`) get
  the next ids after the highest one, in list order; the response carries
  them.
- `name`: trimmed, 1–40 characters, no `,` `=` or line break, unique in
  the profile (case-sensitive), not 节点选择 / 自动选择, and not a client
  built-in in any case: DIRECT / REJECT / REJECT-DROP, mihomo's PASS /
  COMPATIBLE, PROXY (Quantumult X `proxy`, Shadowrocket `PROXY`) and
  REJECT-IMG / REJECT-DICT / REJECT-ARRAY / REJECT-200 / REJECT-VIDEO /
  REJECT-TINYGIF / REJECT-NO-DROP. It may not start with `#` `;` `[` or
  `//` (Shadowrocket would read the line as a comment / section). v0.17:
  names stored before these checks are renamed at render (`PASS` →
  `PASS 分组`, leading `#` `;` `[` `//` dropped; server and external group
  names get the same cleanup). Node names equal to one of these built-ins are
  renamed too (`direct` → `direct 2`); servers and external subscriptions
  become `服务器 <id>` / `外部订阅 <id>`.
- `kind`: `select` (手动选择) · `url-test` (自动测速，选延迟最低) ·
  `fallback` (故障转移，按顺序用第一个能用的) · `load-balance` (负载均衡).
- `members` (explicit, in order; trimmed, repeats dropped):

  | member | means |
  |---|---|
  | `proxy` / `auto` | the built-in 节点选择 / 自动选择 |
  | `direct` / `block` | DIRECT / REJECT |
  | `server:<id>` | every node of that server the subscriber receives, in order |
  | `node:<id>` | one node (`Node.id`: a server's node or an external subscription's node) |
  | `ext:<id>` | every node of that external subscription the subscriber receives |
  | `group:<id>` | another custom group of the same profile (not itself, no loops) |

- `include` / `exclude` (按名字自动加入): every node the subscriber
  receives whose name contains one of `include` (case-insensitive; a
  keyword end that is an ASCII letter must not touch another ASCII letter,
  so `US` matches `US 01`, `lisa-us-600g`, `US01` but not `Russia`; other
  keywords are plain substrings) and none of `exclude` is appended after `members`, in the
  subscription's node order. Trimmed, empty ones dropped, at most 20 each,
  each at most 40 characters. `exclude` only filters these automatic
  additions.

Members are expanded per subscriber when the subscription is rendered:
whatever the subscriber does not get (servers they may not use, external
nodes without `includeExternal`, deleted servers / subscriptions / nodes)
simply vanishes; deleting something a group references is never refused,
and (v0.17) a profile still saves with such a stale `server:` / `ext:` /
`node:` member (only `group:<id>` members are checked against the
submitted groups). In sing-box output a shadow-tls wrapper outbound is
tagged `<node> (stls)`, or `<node> (stls) 2`, … when a group or node
already has that name.
Repeats are dropped (first wins). Missing nodes never turn a group into a
direct connection: a group (custom, server or external) left without members,
because the subscriber does not get them or the client does not support them,
becomes a `select` with only 自动选择 (节点选择 when 节点选择 does not list the
group), with the preview warning
「分组「X」在这份订阅里没有可用节点，改走「自动选择」」. When only the members in
front of `direct` are missing, that group is put in front of it, also with a
warning; `direct` listed first (or only after `block`) stays first. Without any usable node 自动选择
rejects (「这份订阅里没有可用节点，要走代理的网站会打不开」). 节点选择 lists
自动选择, then the custom groups that do not contain 节点选择 themselves
(directly or through other custom groups: the clients refuse loops), then
the external groups, the own nodes and DIRECT. A node named like a custom
group is renamed (`AI` → `AI 2`); an automatic server / external group
named like one moves to `服务器 <id>` / `外部订阅 <id>`. Preview warnings
name a group target as `分组「X」` (an unknown id: `已删除的分组（group:<id>）`,
the rule then uses 节点选择).

Per client:

| kind | Clash / mihomo | sing-box | Shadowrocket | Quantumult X |
|---|---|---|---|---|
| `select` | `select` | `selector` | `select` | `static` |
| `url-test` | `url-test` (`url`, `interval: 600`, `tolerance: 50`) | `urltest` | `url-test,…,url=…,interval=600,tolerance=50,timeout=5` | `url-latency-benchmark` (`check-interval=600, tolerance=50`) |
| `fallback` | `fallback` (`url`, `interval: 600`) | `urltest` + warning | `fallback,…,url=…,interval=600,timeout=5` | `available` (v0.31: no parameters; `check-interval` is a parameter of `url-latency-benchmark` only) |
| `load-balance` | `load-balance` (`url`, `interval: 600`, `strategy: consistent-hashing`) | `urltest` + warning | `load-balance,…,url=…,interval=600` | `round-robin` (v0.31: no parameters) |

DIRECT / REJECT members: `DIRECT` / `REJECT` (Clash, Shadowrocket),
`direct` / `reject` (Quantumult X), a `block` outbound (sing-box). In the
groups that become a `urltest` for sing-box `block` members are left out with
a warning, unless nothing else is left. The plain
share-link subscription carries nodes only. Global rules and external
group mappings never use `group:<id>` (`PUT /api/external-subs/{id}/groups`
refuses it).

Validation (400 `规则方案无效`, `problems` prefixed `分组 #<n>「<name>」：`):
`名称不能为空，最多 40 个字符`, `名称不能包含逗号、等号或换行`,
`名称不能以 # ; [ 或 // 开头`, `名称不能用「X」（客户端内置的名字）`, `名称和其他分组重复`,
`类型 "x" 无效（可选 select、url-test、fallback、load-balance）`, `编号无效`,
`编号 <id> 重复`, `成员 "x" 无效`, `成员不存在（group:<id>）`,
`分组不能包含它自己`,
`名字关键词最多 20 个`, `名字关键词最多 40 个字符`,
`分组至少要有一个成员或一个名字关键词`; unprefixed: `最多 50 个分组`,
`分组之间不能互相包含（A → B → A）`; a rule / `finalTarget` naming a group
not in the submitted `groups`: `规则 #<n>：出口指向的分组不存在` /
`兜底：出口指向的分组不存在`.

### Device-private rule profiles (v0.32)

A device on a shared profile can take a private copy of it (设备专用的规则方案)
and change it without touching any other device or subscriber. The copy is
an ordinary `RuleProfile` with `ownerDeviceId` set; everything is copied
(rules with order / enabled / note, `groups` with their ids so every
`group:<id>` keeps working, `finalTarget`, `inheritGlobal`, `excludeGlobal`,
`geoipNoResolve`); only the profile id and the rule ids are new. Its name is
`<source> · <device>` (at most 64 characters, ` (2)` … on a clash); a
device rename renames a copy that still has that automatic name. At most one
copy per device. The compiled config does not change by copying.

Every call below has no body, runs in one store transaction and one config
apply (`apply`):

- `POST /api/devices/{id}/rule-profile/copy` → `{device, profile, apply}`.
  409 `{code: "no_rule_profile"}` (这台设备还没有选规则方案), 409
  `already_private` (这台设备用的已经是它专用的规则方案), 404 unknown device.
- `POST /api/devices/{id}/rule-profile/recopy` → `{device, profile, apply}`:
  overwrites the copy with the source's current content (name and owner
  kept, `copiedFromName` / `copiedAt` updated). 409 `not_private` (这台设备没有专用的规则方案),
  409 `source_deleted` (原来的规则方案「X」已经删除，不能重新复制), 400 `规则方案无效` + `problems`.
- `POST /api/devices/{id}/rule-profile/revert` → `{device, apply, deletedProfileId}`:
  back to the source, the copy is deleted. 409 `not_private`, 409
  `source_deleted` (原来的规则方案「X」已经删除，请在上面换一个方案), 400 `设备校验失败`.

`PUT /api/devices/{id}` body `dropPrivateProfile` (bool, default `false`):
changing `ruleProfileId` away from the device's private copy (to another
profile or `0`) deletes the copy and needs `dropPrivateProfile: true`;
otherwise 409 `{code: "private_profile_drop", profileId, profileName}`
(这台设备现在用的是它专用的规则方案「X」。换成别的方案会删除这份专用方案，请刷新页面确认后再换).
The flag is ignored when there is no copy or the id does not change.
Deleting a device (also `POST /api/devices/batch` `delete`) deletes its copy.

Rejections:

| Case | Answer |
|---|---|
| a device (`POST` / `PUT /api/devices`) takes another device's copy | 400 `设备校验失败`: 规则方案「X」是设备「Y」专用的，不能给别的设备用。可以选一个共享的方案，或者在那台设备上改 |
| a subscriber (create / update) takes a copy | 400 `订阅用户无效`: 规则方案「X」是设备「Y」专用的，订阅用户不能用 |
| `DELETE /api/rule-profiles/{copy}` | 409 `rule_profile_in_use`: 这是设备「Y」专用的规则方案，请在设备的「分流规则」里改回共享方案或换掉它 |
| `GET /api/rule-profiles/{shared}/picks` | 400 只有设备专用的规则方案才能给设备选节点 |
| `GET /api/config-graph?profile=<copy>` | 404 这是设备「Y」专用的规则方案，请在这台设备的规则走向里查看 |
| `POST /api/config-check/apply` `profile.geoipNoResolve` on a copy | 400 设备专用的规则方案不用这个设置 |
| `PUT /api/rule-profiles/{id}` with an `ownerDeviceId` that is not the stored owner (the editor's copy was deleted and its id reused) | 409 `profile_replaced`: 这个规则方案已经删除，现在这个编号是另一个方案。请刷新页面 |

Deleting the source keeps its copies (`copiedFromId` becomes `null`,
`copiedFromName` keeps the source's last name); they can no longer be
recopied or reverted. A source rename is not followed (`copiedFromName` is
the source's current name while it exists). A device rename that renames
its copy also moves the copy's `updatedAt`.

`GET /api/rule-profiles/{id}/picks` (a copy only) → `{deviceId, deviceName, groups: SelectPick[]}`,
the 手动选择 (`select`) groups as the owner device uses the saved copy:
`SelectPick` = `{groupId, name, current, stopped?, candidates: [{member, byName?, exits: OutboundRef[], fixed?, stopped?: OutboundRef[]}]}`.
`candidates` are in the order the device tries them: the explicit members,
then the nodes the name keywords add (`byName: true`, member `node:<id>`;
disabled ones included). `exits` is what a candidate resolves to (first =
used), `fixed` a `direct` / `block` member; both empty = no usable node.
`stopped` (only when `exits` is empty) is what it resolves to when disabled
nodes count too. `current` is the index the device uses, exactly as it
routes: the first candidate with `exits` or `fixed`; when that one has no
exits (直连 / 拦截, or nothing), the first candidate with `exits`, `stopped`
or `fixed` instead, and `stopped: true` on the pick when that is a
`stopped` one (the device goes through the disabled nodes: a group never
turns into a direct connection because its nodes are disabled). `-1` =
none (blocked). To make a device use a member, move it to the front of
`members` and `PUT` the copy.

Elsewhere:

- Effective rules / explain: `source.profilePrivate: true` on the profile
  layer of a copy; the explain reason reads 命中这台设备专用的规则方案「X」的规则 #n：….
- `GET /api/rule-profiles/{copy}/check` checks the owner device (its options,
  its default) and keeps only findings whose `rule` or a `by` entry is in
  the `profile` layer, and `checks` (configcheck of the device) that point
  at a profile rule.
- 风险检查 (`GET /api/config-check`) has no subject for a copy; its rules are
  checked with the owner device (links `/rules/profiles/<copy>?rule=<id>`).
- 待处理请求: `POST /api/requests/inspect` scopes carry `private: true` for a
  copy (it reaches the owner device only); rules applied into it name it
  `设备专用规则方案 X`.
- `PUT /api/rule-profiles/{copy}` validates and applies as for a used profile,
  except the subscription-only fields: `finalTarget`, `inheritGlobal`,
  `excludeGlobal` and `geoipNoResolve` keep their stored values whatever the
  body says and are not checked (the editor hides them; a 兜底 whose
  external subscription or node has gone since never blocks a save).
- The 兜底 of a copy is not a use of a node: it never blocks turning off
  保留直连节点 or removing an 额外中转 (the rules and groups of a copy do).
- New subscribers' default profile is the first shared one (「默认（国内直连）」
  is created when only copies exist).
- A rule-set delete guard names a copy `规则方案 X（设备 Y 专用）的规则 #n`.
- Backups hold copies like any other profile; an older backup restores with
  every profile shared.

### Subscription port (`-sub-listen`, default `0.0.0.0:8881`)

Only these routes; no cookie, no UI. Unknown / disabled / expired tokens →
404; per-IP rate limit → 429.

- (v0.33) `POST /sub/agent/report`: a server's 状态上报 (sy-agent protocol v1).
  **Only on this port**: the panel's own listener does not serve it.
  `Authorization: Bearer <token>` (64 lowercase hex, the token of
  `report.json`; the panel keeps its sha256 hex, `relays.report_hash`,
  migration 31), `Content-Type: application/json`, body ≤ 8 KiB:

  ```json
  {"v":1,"agent":"0.33.0","cpu":12.5,"memTotal":33101234176,"memAvail":25156608000,
   "diskTotal":105088483328,"diskUsed":7944916992,"rx":123456789,"tx":98765432,
   "rxRate":48701,"txRate":1200,"uptime":527571,"load1":0.08,"load5":0.04,"load15":0.01,
   "os":"ubuntu","arch":"x86_64","probes":[{"id":12,"ms":34,"sent":3,"lost":0,"err":""}]}
  ```

  `rx` / `tx` bytes since boot of the real interfaces (as StatusScript);
  `rxRate` / `txRate` bytes/s between the agent's own last two samples
  (absent on its first report); `probes` only when it has results of
  probes it was given (`err`: `timeout|refused|reset|unreachable|resolve|other`,
  "" = none; `ms` the median of the answered attempts, a refusal counts as
  answered). Sanitised: `os` / `arch` / `agent` keep at most 32 of
  `[A-Za-z0-9._-]`; numbers are clamped (no negatives, `cpu` 0–100,
  `memAvail` ≤ `memTotal`, `diskUsed` ≤ `diskTotal`; `x86_64` / `aarch64`
  are shown as `amd64` / `arm64`). The time of a report is when the panel
  received it, never the server's clock. Unknown fields are ignored.

  `200 {"next": 3, "probe": [{"id": 12, "host": "1.2.3.4", "port": 443}]}`:
  `next` = seconds until the next report (3 while the 服务器 page is
  watched, else 30; the agent clamps it to 1–300); `probe` (omitted when
  none, at most 32 per answer) = TCP targets to dial now (经中转测延迟), the
  results go in a report sent right away. Errors (plain text bodies):
  `401` missing / malformed / unknown token (one answer whatever was wrong;
  counted towards the per-IP unknown-token limit like a bad `/sub/` token:
  10 a minute block the address, its subscriptions included, with `429`),
  `413` body over 8 KiB, `400` not a v1 report (bad JSON, `v` < 1), `429`
  the address is limited, `503` the database failed. A **disabled** server
  is answered `200 {"next": 60}` and nothing is recorded (it is back within
  a minute of being enabled again). A server's own (authenticated) reports
  do **not** count towards the per-IP request limit (behind a reverse
  proxy that is not in `trustedProxies` every server shares one address),
  and are admitted however many other addresses the limiter tracks (only
  their address's unknown-token limit applies), so a flood of
  subscription requests from many addresses cannot lock the servers out. The token is never
  logged; the first report of a server (and the first after 90 s without)
  is logged at info `agent report: server reporting server=<id>
  agent=<version> ip=<ip>`, a missing / unknown token at warn once a
  minute per address.

- `GET /sub/{token}`: format by User-Agent (clash/mihomo/stash → clash,
  Quantumult → quanx-nodes (v0.31.1; quanx before), sing-box/SFI/SFA →
  singbox, Shadowrocket / v2rayN / unknown → links).
- `GET /sub/{token}/{target}`: explicit format. Shadowrocket: add
  `/sub/{token}` as the node subscription and `/sub/{token}/shadowrocket` as
  the config (rules + groups). Quantumult X (v0.31): `[general]` is only
  `server_check_url=<test URL>`, written right after `=` and over plain
  `http://` (the app's sample style; `server_check_url = https://…` made
  it refuse the whole config as 关联配置 with "malformed server check
  URL"); an empty `resource_parser_url` is no longer written.
  v0.31.1: `quanx-nodes` is the node list of Quantumult X (节点 → 引用 /
  `[server_remote]`): the `[server_local]` lines of `quanx` alone, one per
  line, no section header (a whole config there is reported as "response
  invalid"); without a usable node it is one comment line and the preview
  warns.
- `GET /sub/{token}/rules/{geosite-<n>|user-<n>}.{clash|shadowrocket|quanx}`:
  converted rule sets (cached 24 h under `<data>/subscribe/rulesets`).
  Clash lists also carry ports, networks, sources, regexes and AND / OR / NOT;
  Shadowrocket and Quantumult X lists only domains, suffixes, keywords and IP
  ranges. A rule a list cannot carry is left out, never widened; for inline
  sets the preview warns once per set with their number. A Clash rule that
  inverts an inline set with something left out is skipped with a warning.
  Clash and Shadowrocket lists that left something out start with the comment
  `# 有 N 条规则无法转换，已跳过`; v0.31.1: Quantumult X lists (`quanx`,
  `quanx-host`, `quanx-ip`, `rule-<hash>.quanx`) are rule lines only, each
  ending in `\n`, never empty (a list without an entry is
  `HOST,empty.invalid,proxy`), no comment, BOM or CR.
  v0.31.1: every rule file served is logged at info
  (`subscription: rule file subscriber=<id> file=<name> status=200
  bytes=<n> skipped=<n> dur=<d> ua=<ua>`, `skipped` only for converted
  lists), every refused one at warn with its status and why (404 unknown
  name / set not used by the subscriber's rules / `rule-<hash>` of rules
  changed since, 502 rule-set source or conversion, 503 build / settings);
  the token is never logged. A config or node list served is logged as
  `subscription: served subscriber=<id> target=<t> bytes=<n> ua=<ua>`.
  v0.26: `quanx-host` / `quanx-ip` are the domain and the IP entries of
  `quanx`, and `rule-<hash>.quanx` holds lines written in the profile itself
  that have to stand between two lists. Quantumult X configs order them as
  domain lists (`inserted-resource=true`), domain lines, `HOST-KEYWORD,.`
  (防 DNS 泄露), IP lines, IP lists, `final`; `[dns]` uses DoH, with `.lan`,
  `.local`, `.internal`, `.home.arpa` and `captive.apple.com` left to the
  system. The app's own setting 分流匹配优化 (on by default) still prefers
  HOST to HOST-SUFFIX to HOST-KEYWORD; the preview warns where that changes
  the outcome of lines written in the profile.
- v0.28 nodes behind a relay: clash has the relay as a proxy 「中转 · <name>」
  outside all groups (there is a `GLOBAL` group for that reason) and
  `dialer-proxy` on the node, singbox `detour`.
  shadowrocket, quanx and links cannot chain; v0.29: they get the node at the
  relay's 转发端口 for it instead, and the node is direct (with a warning) only
  while the relay has no such port. Clash and singbox take the 转发端口, too,
  for what the relay cannot carry for them: at a host name hysteria /
  hysteria2 / tuic in clash and naive in singbox (the client resolves it before
  the relay), and every node while the 订阅中转 is not deployed. Direct, with a
  warning: nodes of external subscriptions, and the cases above without a
  转发端口. A relay with changes to deploy is used, with a warning.
- Headers: `Content-Type` and an exact `Content-Length` (never chunked);
  `subscription-userinfo` (period usage, quota, expiry),
  `profile-update-interval: 12`, `content-disposition: attachment;
  filename*=UTF-8''<name>.<ext>`, `profile-title: base64:<name>`. v0.31.1:
  the Quantumult X config (`quanx`, taken by 配置文件 → 下载) has none of the
  last four, only `Content-Type: text/plain; charset=utf-8` and
  `Content-Length`, like a plain file; `quanx-nodes` keeps them.
- 429 (v0.31.1): logged at warn once a minute per client address
  (`subscription: too many requests, refusing for up to a minute ip=<ip>
  path=/sub/…/<rest>`). A request from a private / loopback peer carrying
  `X-Forwarded-For` that is not in `trustedProxies` is logged once per peer
  (`subscription: request forwarded by a proxy that is not trusted …
  proxy=<ip>`): every client behind it shares one rate-limit bucket.
- `Settings.subscriptionBaseUrl` (new, optional): the address put into the UI
  and into rule-set URLs, e.g. `https://sub.example.com`. Empty = the address
  the client used.
- `Settings.trustedProxies` (v0.10.2, optional): reverse proxies in front of
  the subscription port (IPs or CIDR prefixes, at most 32; `/0` rejected)
  whose `X-Forwarded-For` names the client. When the TCP peer is listed,
  `X-Forwarded-For` is read right to left (at most 32 entries) past further
  listed proxies, and the first unlisted address is the client used by the
  subscription rate limit and the fetch log; a malformed entry stops the walk
  at the last genuine address. `X-Real-IP` is never read (a proxy that sets
  only `X-Real-IP` passes the client's own `X-Forwarded-For` through), so the
  proxy must append (`$proxy_add_x_forwarded_for`) or overwrite it. Requests
  from unlisted peers ignore the header. The panel port never believes
  forwarded headers (login / setup throttle use the TCP peer). Empty
  (default) = trust nobody. Saved changes apply immediately; changes made
  outside `PUT /api/settings` (restore) within 5 s. Do not list `127.0.0.1`
  when the port is reached through a plain TCP tunnel (frp `tcp`, ssh -L):
  those connect from loopback without adding the header.

### External subscriptions

`ExternalSub`: `{id, name, urlHint (masked; the URL itself is never returned), ua, intervalMin, enabled, position, importRules, applyLocal, finalGroup, lastFetchAt, lastOkAt, lastError, lastResult: {added, updated, removed, disabled, rules, warnings}, userinfo: {upload, download, total, expire}|null, nodeCount, ruleCount, warnCount}`.

- `GET /api/external-subs` → `ExternalSub[]` (priority order).
- `POST /api/external-subs` body `{name, url, ua?, intervalMin? (60-10080, default 720), enabled?, importRules? (default true), applyLocal? (default true)}` → 201 `{subscription, result, error?}` (first refresh included).
- `GET /api/external-subs/{id}` → `{subscription, groups: ExtGroup[], providers: [{name, url, behavior, format}]}`.
- `PUT /api/external-subs/{id}` same body (partial; a new `url` refreshes) → `{subscription, apply}`.
- `DELETE /api/external-subs/{id}` → `{keptNodes: [names], apply}`: nodes still referenced become ordinary nodes.
- `PUT /api/external-subs/order` body `{ids: [..]}` → `ExternalSub[]`.
- `POST /api/external-subs/{id}/refresh` → `{subscription, result, error?}`.
- `GET /api/external-subs/{id}/rules` → `{rules: [{id, position, raw, match|null, group, warning, target}], groups}`.
- `PUT /api/external-subs/{id}/groups` body `{targets: {"<their group>": "<target>" | ""}}` (`""` = automatic) → `{groups, apply}`.
  `ExtGroup`: `{name, target, auto, hint}`.

**v0.13 download / node routing.** `ExternalSub` has two new fields:

| field | type | meaning |
|---|---|---|
| `fetchServerId` | number \| null | 下载订阅经由: the subscription and its rule providers are downloaded through this server's SSH login; null = directly |
| `nodesRelayId` | number \| null | 节点经由中转机: every node of the subscription uses this relay (`relay_id`); null = the nodes connect directly |

POST/PUT accept both fields: absent = keep, `null` or `0` = direct, N = that server.

- `fetchServerId` needs a server with saved SSH credentials and a confirmed host key (any role).
- `nodesRelayId` needs a server with the relay role (`服务器 X 没有开启「中转」功能，节点不能经由它`).
- Changing `nodesRelayId` moves all of the subscription's nodes at once and clears their latency results. New nodes added by a refresh take it as well.
- When the tunnel cannot be opened, the refresh fails with `经服务器 X 下载失败：…` (recorded as `lastError` / alert `ext_failed`).
- Rule providers fetched through a server must resolve, on the panel, only to public addresses. Loopback, link-local, private (RFC1918/ULA) and CGNAT addresses are refused with `规则集下载地址不能是本机或链路本地地址`.

Nodes: `extSubId`, `extSubName`, `extRemoved` (vanished from the subscription
but still referenced: disabled instead of deleted). External nodes are
refreshed by their subscription: PUT only changes name / enabled (409
`ext_managed` otherwise), DELETE → 409 `ext_managed`.

Local devices: new effective-rule layer `external` (after `global`): the
rules of the external subscription the device's default node belongs to,
when that subscription has `importRules` and `applyLocal`. Targets: their
DIRECT/REJECT groups → direct/block, everything else → the device's default
node. `source` carries `extSubId`, `extSubName`. Explain reasons read
「命中外部订阅「X」的规则 #n」.

### Usage workbench

Statistics come from `sy-agent` on each server (pulled over SSH every 15 min;
servers need saved SSH credentials). `range`: `24h` (hourly), `7d` (hourly),
`30d` / `90d` (daily). Byte values are approximate (very short connections can
be missed). Subscriber key `0` = 本机 (Switchyard's own nodes).

- `GET /api/usage/summary?range=&by=subscriber|server` →
  `{range, from, to, step, by, kpi: {today, month, rangeTotal, activeSubscribers, openAlerts}, series: [{key, name, total, points: [{at, key, up, down, conns, ips}]}]}` (series sorted by total desc).
- `GET /api/usage/subscribers?range=` → `{rows: [{id, name, enabled, active, pausedReason, quotaBytes, periodStart, periodUsed, rangeUp, rangeDown, expiresAt, lastActive, peakIps24h, fetchIps24h, lastFetchAt, lastFetchUa}], owner: {up, down}}`.
- `GET /api/usage/subscribers/{id}?range=` → `{subscriber, step, series (key = server id), fetchLog: FetchLog[]}`.
- `GET /api/usage/servers?range=` → `{rows: [{id, name, statsEnabled, trafficQuotaGb, trafficResetDay, trafficMode, warnPercents, periodStart, periodEnd, periodRx, periodTx, periodUsed, pct, level, periodTraffic, projected, rangeUsers, lastOkAt, lastError}], traffic: [{at, serverId, rx, tx}], step}`.
  v0.16: `periodRx` / `periodTx` are the period's NIC totals (rx = into the
  server, tx = out of it); `periodUsed` counts them by `trafficMode`;
  **`periodTraffic` now equals `periodUsed`** (it was always rx+tx);
  `projected` is linear over the period once more than 24 h passed (0
  before); `pct` is `periodUsed / quota × 100` (0 without a quota); `level`
  `ok | warn | crit`.
- `GET /api/usage/fetch-log?subscriber=&limit=` → `[{id, subscriberId, at, ip, ua, target, status}]`.
- `POST /api/usage/refresh` → `{results: [{serverId, name, ok, hours, error?}]}` (pulls now, then re-evaluates quotas / alerts).
- `GET /api/usage/export.csv?range=&by=` → CSV (UTF-8 BOM).
- `GET /api/alerts[?all=1]` → `[{id, kind, ref, level: info|warn|crit, message, createdAt, updatedAt, resolvedAt}]`.
  Kinds: `quota_near quota_used expire_near expired sharing server_quota agent_stale cert_expiring ext_failed ext_low server_expiring host_quota` (v0.16) `push_failed` `sub_relay_blocked` (v0.28) `sub_fwd_blocked` (v0.29) `connlog_paused` (v0.32: the 连接 page's 长期保存 is paused, ref `connlog`; see "Connections")
  (warn: subscriber changes did not reach the server in 3 tries in a row, or wait because an uninstall did not finish; clears itself after a successful deploy or uninstall);
  `ref`: `subscriber:<id>`, `server:<id>[/<inbound>]`, `ext:<id>`, `host` (this machine).
- `POST /api/alerts/{id}/resolve` → 204.

## 检查版本 / 一键升级 (v0.13)

All routes need a login.

`GET /api/system/version` — the last release check (cached; checked again when older than 6 hours).
```json
{
  "current": "v0.12.0", "latest": "v0.13.0", "newer": true, "comparable": true,
  "notes": "…", "url": "https://git.lingyu.org.cn/yanyu/proxy-router/releases/tag/v0.13.0",
  "publishedAt": "2026-11-01T10:00:00Z", "checkedAt": "2026-11-30T03:00:00Z", "assetOk": true,
  "mode": "panel", "command": "", "autoUpgrade": false, "error": ""
}
```
- `comparable` is false for `dev`, `-dirty` and git describe builds (`v0.12.0-3-gabc1234`); `newer` is then false, and `latest` is still reported.
- `assetOk`: the release has `switchyard_<tag>_linux_<arch>.tar.gz` and `checksums.txt`.
- `mode`:
  - `panel`: the one-click upgrade works (install.sh set up `switchyard-upgrade.path`).
  - `docker`: running in a container.
  - `systemd-legacy`: installed by install.sh before the upgrade helper existed.
  - `manual`: anything else.
- `command`: what to run on the server when `mode` is not `panel`.
- `error`: the error of the last check (`""` when it worked); the other fields may be older.

`POST /api/system/version/check` — check now. Same body as above; `502 {code: "version_check_failed"}` when the release server cannot be reached.

`POST /api/system/upgrade` `{ "version": "v0.13.0" }` (optional; default: the latest checked tag, otherwise `"latest"`) → `202 {version, status}`. The service writes `<data>/upgrade/request`; the root helper (`install.sh --upgrade-from-panel`) installs the release and restarts Switchyard. Errors:
- `409 upgrade_unsupported` with `{mode, command}`:
  - docker: `docker compose pull && docker compose up -d`
  - otherwise: `curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --upgrade`
- `409 upgrade_busy`: already requested or running.
- `409 upgrade_no_package`: the release has no package for this server.
- `400`: invalid version.

`GET /api/system/upgrade` — `{state, from, to, error, at, pending, requested?, stuck?, log, mode, current}`.
- `stuck`: the pending request has not been picked up for 2 minutes (the upgrade service on the server is not running); it no longer blocks a new request.
- `state`: `""`, `running`, `done`, `failed` or `rolled_back`.
- `log`: the last 4 KiB of `upgrade.log`.
- `current`: the version of the answering process.

After the restart all sessions are gone (401): log in again.

Installer handoff: an upgrade (panel or `--upgrade`) downloads and verifies the package, then `exec`s the package's own `install.sh` (environment `SWITCHYARD_HANDOFF_PKG` and, for a panel upgrade, the status / log channel), so the new version's unit and helpers are written by the new installer. Packages whose installer does not support the handoff are installed by the running script as before.

`PUT /api/system/upgrade/settings` `{ "autoUpgrade": true }` → `{upgrade: {autoUpgrade}, mode}`. Stored in `Settings.upgrade`, which `GET /api/settings` returns but `PUT /api/settings` ignores (like `gateway`). With auto-upgrade on, Switchyard upgrades itself to a newer release between 03:00 and 05:00 server time:
- only in `panel` mode;
- each version is tried automatically once;
- versions that failed or were rolled back are never retried automatically.

## sing-box handover on upgrade (v0.14)

- The Clash API secret is generated once and kept in the database (kv `clash_secret`), so the same data compiles to identical config bytes on every start.
- Before stopping the service for an install / upgrade, `install.sh` writes `<data>/sing-box/handover` (unix time, valid 5 minutes) as the service user. On SIGTERM with a fresh marker switchyard leaves sing-box running (writes `<data>/sing-box/detached` and the log offset `sing-box.log.off`) instead of stopping it.
- At boot switchyard adopts a running sing-box when the pidfile process runs our `config.json` (Linux: `/proc/<pid>/cmdline`, no `ps` needed), from the same binary file (`/proc/<pid>/exe`, not replaced) and answers the Clash API with our secret. If the compiled config equals the running one, the boot apply is a no-op (as for a sing-box this switchyard started itself); otherwise sing-box restarts once.
- The systemd unit uses `KillMode=process`, `OOMPolicy=continue` (a sing-box killed for lack of memory is restarted by Switchyard, a killed rule-set conversion is only a failed download) and `TimeoutStopSec=30`. After every stop it runs `switchyard reap-sing-box -data <data>` (service user): a fresh `detached` marker leaves sing-box for the next start; otherwise a leftover sing-box running our config (after a crash, OOM or stop timeout) is stopped. The 旁路由 cleanup hook `gateway-forward.sh cleanup <data>` keeps `table inet sing-box` while our sing-box still runs.
- sing-box output goes to `<data>/sing-box/sing-box.log` (truncated beyond 8 MB) and is forwarded to switchyard's log.
- `switchyard reap-sing-box -data DIR` prints one line and exits 0. The server now rejects unknown positional arguments.

## 备份与迁移 (v0.15)

All `/api/system/backup/*` routes need login. Upload routes take `multipart/form-data` and require the browser's `Origin` header (or `Sec-Fetch-Site: same-origin`). Uploads are limited to 512 MiB and are streamed into a temporary file in the data dir.

**POST /api/system/backup/export** (JSON) `{"adminPassword": "...", "password": "..."}`
- 200 `application/octet-stream`, `Content-Disposition: attachment; filename="switchyard-backup-<host>-<YYYYMMDD-HHMM>.sybak"`, with an exact `Content-Length`. The file holds a consistent copy of the database (taken while running) and `relay-secret.key`, encrypted with the password (scrypt + AES-256-GCM).
- 400 `{"code":"weak_password"}` – password shorter than 8 characters.
- 403 `{"code":"bad_admin_password"}` – wrong admin password (rate limited like login; 429 `throttled`).

**POST /api/system/backup/inspect** fields `file`, `password`
- 200 `{"manifest":{"format":1,"appVersion":"v…","schema":N,"createdAt":"RFC3339","hostname":"…","counts":{"servers":n,"nodes":n,"devices":n,"subscribers":n,"externalSubs":n,"globalRules":n}},"compatible":true,"problem":""}`. `compatible:false` with a Chinese `problem` when the backup is damaged.
- 400 `{"code":"bad_password"}` 「密码不对，或者文件已损坏」 – wrong password or a modified/truncated file (cannot be told apart).
- 400 `{"code":"bad_file"}` – not a Switchyard backup, or no file.
- 409 `{"code":"too_new"}` 「这个备份来自更新的版本 vX，请先把本机升级到同版本或更新」.
- 413 `{"code":"too_large"}`.

**POST /api/system/backup/restore** fields `adminPassword` (the current admin password, required, sent before `file`; 403 `bad_admin_password`, rate limited like export), `password`, `keepLocal` ("1" default / "0"), `keepAccount` ("1" default / "0"), `file` (last)
- Checks the backup like inspect (same errors; also 400 `incompatible`, 409 `busy`) and stages it in `<data>/restore-staging/`. The next start of Switchyard applies it.
- `keepLocal=1` keeps this machine's proxy listen address, public host, subscription address, trusted proxies, 旁路由 settings (except the 本地解析 records, v0.34, which come from the backup), auto-upgrade and web listen address. Everything else (servers, nodes, devices, rules, subscriptions, usage history, other settings) comes from the backup. The Clash API secret of this machine is always kept, and so is its 本机流量 (v0.16: the `host_traffic_hourly` rows, the host quota settings of `/api/traffic/host/settings` and the NIC counter state): it meters this machine's own network card, so neither another VPS's figures nor an older copy of this one's replace it. A restore into an empty data dir keeps the backup's.
- `keepAccount=1` keeps this machine's admin username and password.
- 202 `{"restarting":bool,"mode":"panel"|"docker"|"systemd-legacy"|"manual","message":"…"}`. With `restarting:true`, Switchyard exits shortly after the response (exit code 75) and systemd or Docker starts it again; all browsers have to log in again. With `restarting:false`, the user must restart Switchyard; nothing changes until then.

**DELETE /api/system/backup/pending** cancels a staged restore that has not been applied yet (409 `busy` while staging, 409 `applying` during an apply).

**GET /api/system/backup/last** → `{"restoredAt":"RFC3339"|"","from":"host","appVersion":"v…","ok":bool,"error":"…","rolledBack":bool,"backupDir":"before-restore-…","pending":bool}`. This is the result of the last restore. `pending` means a staged restore waits for the next start; then `pendingRestore: {stagedAt, from, appVersion, createdAt}` describes it.

**POST /api/auth/setup/inspect**, **POST /api/auth/setup/restore** (no login) – the same as inspect/restore, plus the field `token` (the first-run setup token). Only allowed while no admin account exists:
- 409 `already_setup` once an admin exists.
- 403 `token_invalid` / `token_expired` for a bad or expired token.
- Rate limited per client.
- `token` must come before `file` (400 `token_first` otherwise); a bad token is refused before the upload is stored.
- `GET /api/auth/setup/last-restore` (no login, only while unclaimed) → `{ok, error}` of the last first-run restore, so the setup page can say why it did not work.
- On setup/restore the account always comes from the backup, `keepLocal` is optional (default "1"), and the setup link is used up.

Not in a backup (v0.32): the 连接 page's log files under `<data>/logs/connections/` (the household's browsing history). A backup never contains `logs/`, and a restore neither replaces nor moves them; only the 长期保存 settings (in the database) travel with it.

Safety: the archive may only contain plain USTAR regular files (`manifest.json`, `switchyard.db` ≤ 512 MiB, `relay-secret.key`). The boot-time apply records which files it moved aside and retires its markers before anything else, so a crash at any point (even during a rollback) never deletes the previous database or key; if a rollback cannot complete, Switchyard refuses to start and logs the paths to recover from instead of starting with an empty database. The systemd unit treats exit 75 as a deliberate restart (`SuccessExitStatus=75`, `RestartForceExitStatus=75`).

## 实时推送 /api/live (v0.16)

One authenticated WebSocket per browser tab replaces polling for live data.
Every topic also has an HTTP endpoint (the fallback the UI uses when the
socket cannot be opened, e.g. a reverse proxy without WebSocket upgrade).
The UI switches to that fallback only when no socket has opened on the page
yet (two failed handshakes in a row) or the server refuses what it sends
(1008); once a socket worked, a drop is treated as an outage (restart,
upgrade, sleep) and it keeps reconnecting with backoff (1 s … 30 s). The
fallback keeps at most one request per endpoint in flight. Numbers that
stopped updating (reconnecting, or the fallback requests fail) are dimmed
and marked 「数据已过期」.

### Handshake

`GET /api/live` with `Upgrade: websocket`.

| Check | Failure |
|---|---|
| Session cookie `sy_session` (same as the API) | 401 `未登录` |
| `Upgrade: websocket` header | 426 `需要 WebSocket` |
| `Sec-Fetch-Site` empty / `same-origin` / `none`; `Origin` **required** and equal to `Host` or one of `X-Forwarded-Host` | 403 `跨站请求被拒绝…` |
| At most 32 sockets in total and 8 per session | 429 `实时连接过多` |

No compression. Client frames are limited to 4 KiB (the socket is closed
with 1009 above that).

### Protocol v1 (JSON text frames)

Server → client: `{"t": "<topic>|hello|error|pong", "at": "RFC3339 UTC", "data": {…}}`.

```jsonc
{"t":"hello","at":"…","data":{"v":1,"topics":["devices","gateway","nodes","failover","host","alerts","servers","serverPing"],
  "heartbeatSec":25,"fastIntervalSec":2,"slowIntervalSec":10}}
{"t":"error","at":"…","data":{"code":"unknown_topic","message":"…","topic":"x"}}   // socket stays open
```

Client → server:

```jsonc
{"op":"sub","topics":["devices","gateway"]}
{"op":"unsub","topics":["gateway"]}
{"op":"ping"}          // answered with {"t":"pong"}
```

- Every `sub` is answered with the current snapshot of each newly
  subscribed topic (built from memory; `available:false` before the first
  poll). Unknown topics give an `error` frame; known ones still apply.
- Invalid JSON, a binary frame or an unknown `op` closes the socket with 1008.
- `hello.data.v` is the major version; v1 only gains fields / topics. A
  client that sees another `v` falls back to HTTP.
- Units: bytes are integers, rates bytes/s, times RFC3339 UTC. `up` =
  client → remote, `down` = remote → client; for NICs `rx` = into the NIC,
  `tx` = out of it.
- The server pings every 25 s (closes with **4408** when the ping fails)
  and re-checks the session; logout, a password change or an expired
  session close the socket with **4401** (the UI goes to /login). 1001 =
  server shutting down, 1011 = write failed.
- A client that does not read only delays itself: each socket keeps at most
  the newest unsent frame per topic and is closed after a 5 s write stall;
  publishing never waits for a socket.

### Topics

| Topic | Pushed | `data` |
|---|---|---|
| `devices` | after every activity poll | same keys as `GET /api/devices/activity`: `{available, devices, gatewayActive, intervalSec, polledAt}` |
| `gateway` | after every activity poll | `GatewayLive` |
| `nodes` | after every activity poll | `NodesLive` |
| `failover` | when the status changed (checked after every controller round and every 60 s) | same as `GET /api/failover` |
| `host` | every 10 s while subscribed | `HostTrafficStatus` |
| `alerts` | when the open set changed (after evaluations, a resolve, and a 60 s safety check) | `{alerts: Alert[]}` (open alerts) |
| `servers` (v0.33) | at most once a second when a 实时状态 view changed (a sample or report, an error, 连接中, a server added / removed / its login edited), and every 5 s anyway (so 在线 ages out to 离线). v0.33: being subscribed is what watches the 服务器 page (reports every 3 s, the SSH fallback; 30 s grace after the last subscriber) | `{servers: {"<id>": …}}`, the `servers` map of `GET /api/servers/status` |
| `serverPing` (v0.33) | when it changed: a round starts (`measuring`) and ends (scheduled or 立即测), the interval setting changed, a server was added / removed / edited (checked every 2 s), a round aged out | `{ping: {"<id>": …}}`, the `ping` map of `GET /api/servers/status` |

While at least one socket is subscribed to `devices`, `gateway` or `nodes`
the activity poller (the only reader of the sing-box Clash API) runs every
2 s; otherwise every 10 s. `?fast=1` on the HTTP fallbacks keeps working
as before (a 15 s lease).

```ts
GatewayLive = {
  available: boolean, polledAt: string|null, intervalSec: number,
  upRate: number, downRate: number,        // exact: Δ sing-box uploadTotal/downloadTotal ÷ elapsed
  connections: number,
  today: { up, down },                     // since local midnight
  split: { direct: {upRate, downRate}, proxied: {upRate, downRate}, other: {upRate, downRate} },
  sinceStart: { up, down }                 // raw sing-box totals since it started
}
NodesLive = {
  available, polledAt, intervalSec,
  nodes: { [ref]: { connections, upRate, downRate, today: {up, down},
                    hop?: { upRate, downRate, today: {up, down} } } },   // ref: node:N | relay:N | direct
  unattributed: { upRate, downRate, today: {up, down} }
}
```

- `split.proxied` = node and relay exits, `other` = total − direct − proxied
  (connections that opened and closed between two polls, unmapped
  outbounds, block).
- Per node, bytes are credited to the outbound a connection leaves through:
  a 备用节点 group credits its active member, never the group. `hop` (relays
  only) counts the bytes of nodes dialled **through** that relay; they are
  not added to the gateway totals.
- The bytes a connection moves after the last poll that saw it are only in
  the gateway total. That residual is credited to the nodes (and the device
  rates) of the connections that closed since the previous poll, weighted by
  what each moved in its last window — exact when they all used one node.
  Nothing is credited after a sing-box restart or a failed poll.
- `unattributed` (短连接 / 未归属) is the rest: connections that opened and
  closed between two polls, or unknown outbounds. Small at the 2 s cadence.

### HTTP fallbacks

`GET /api/devices/activity[?fast=1]`, `GET /api/traffic/live[?fast=1]`
(`{gateway, nodes}`), `GET /api/traffic/host`, `GET /api/failover`,
`GET /api/alerts`, `GET /api/servers/status` (`servers` and `serverPing`
together: `{servers, ping}`).

### Reverse proxies

The proxy must forward the upgrade, e.g. nginx:

```nginx
location /api/live {
    proxy_pass http://127.0.0.1:8880;
    proxy_http_version 1.1;
    proxy_set_header Upgrade $http_upgrade;
    proxy_set_header Connection "upgrade";
    proxy_set_header Host $host;
    proxy_read_timeout 120s;
}
```

## 流量统计 / 流量额度 (v0.16)

All routes need a login; `range` is `24h` | `7d` (hourly) | `30d` | `90d`
(daily, UTC days), like the usage workbench.

- `GET /api/traffic/live[?fast=1]` → `{gateway: GatewayLive, nodes: NodesLive}`.
- `GET /api/traffic/gateway?range=` →
  `{step, from, to, points: [{at, up, down, directUp, directDown, proxiedUp, proxiedDown}], totals: {range: {up, down}, today: {up, down}, month: {up, down}}}`
  (`month` = since the 1st, local time).
- `GET /api/traffic/nodes?range=` →
  `{from, to, rows: [{ref, name, kind: node|relay|direct|unattributed, deleted, serverId, up, down, hopUp, hopDown, today: {up, down}}]}`
  sorted by up+down. Deleted nodes keep their rows (`已删除的节点 #N`).
- `GET /api/traffic/nodes/series?ref=node:3&range=` → `{step, points: [{at, up, down, hopUp, hopDown}]}`;
  `ref` must be `node:N`, `relay:N`, `direct` or `unattributed` (else 400).
- `GET /api/traffic/host?range=` → `HostTrafficStatus` plus `{step, points: [{at, rx, tx}]}`.
- `GET /api/traffic/host/settings` → `HostTrafficSettings`;
  `PUT /api/traffic/host/settings` (partial body) → the saved settings.
  `iface` must be `""` (auto) or an interface of this machine (400
  `找不到网卡`); `quotaGb` 0..1048576; `resetDay` 1–28; `trafficMode` and
  `warnPercents` as for server extras.

All responses include the deltas not yet written to the database.

```ts
HostTrafficSettings = { iface: string, quotaGb: number, trafficMode: 'both'|'out'|'in', warnPercents: number[], resetDay: number }
HostTrafficStatus = {
  available: boolean, reason?: string,     // "本机流量统计只支持 Linux" | "找不到网卡 X"
  iface: string, ifaceAuto: boolean, interfaces: string[],
  rxRate: number, txRate: number, today: { rx, tx },
  settings: HostTrafficSettings, quota: QuotaStatus
}
QuotaStatus = {
  mode, quotaBytes /* 0 = no quota */, periodStart, periodEnd, rx, tx,
  used /* by mode */, pct, projected /* 0 until 24 h of the period passed */,
  crossed /* highest warn percent reached, 0 = none */, level: 'ok'|'warn'|'crit', daysLeft, warnPercents
}
```

### How it is counted

- **Gateway total**: the delta of sing-box's cumulative `uploadTotal` /
  `downloadTotal` (from the same `/connections` body the poller reads; a
  smaller total means sing-box restarted and counts as new).
- **Per node**: each live connection's byte delta since the previous poll.
  The first poll after a start or a failed poll only sets a baseline.
- **This host**: `/proc/net/dev` of the chosen interface (auto: the
  default-route interface, else the 旁路由 LAN interface; never `sy-tun0`,
  `lo` or `docker*`), sampled every 10 s while the `host` topic is watched,
  else every 60 s. A counter that goes backwards or a new boot id counts
  the new value; an interface change starts a new baseline. On a one-armed
  旁路由 LAN traffic enters and leaves the same NIC, so rx and tx both include
  proxied traffic: the figure is the NIC total a provider meters.
  Not Linux: `available:false`.
- Deltas are written in hourly buckets every 10 minutes, on an hour change
  and at shutdown. The counters stored with each write let a restarted
  Switchyard count its own downtime when sing-box (or the machine) kept
  running. A restored backup never bridges from the source machine's
  counters.
- Retention: node hours 35 days, node days / gateway / host hours 400 days.

### Quotas and alerts

Servers (`server-extras`) and this host (`host/settings`) share one
calculator. The period starts at 00:00 UTC on the reset day. `used` is
rx+tx (`both`), tx (`out`) or rx (`in`); quota bytes = GB × 1024³.

| Condition | Alert |
|---|---|
| no quota, statistics off, not a pulled server | cleared |
| used ≥ quota | crit `「X」本期流量已用完：已用 A / 额度 N GB（只计出站）` |
| the highest threshold reached | crit `「X」本期流量已用 P%（A / N GB），还剩 D 天` |
| a lower threshold reached | warn (same text) |
| projected > quota | warn `「X」按目前速度本期约用 B，会超过额度 N GB` |

Kinds: `server_quota` (`server:N`), `host_quota` (`host`). Evaluated every
15 minutes with the usage pull, after every traffic write (host), and right
after the settings are saved.

### Migration (user_version 14)

New tables `gateway_traffic_hourly`, `node_traffic_hourly`,
`node_traffic_daily`, `host_traffic_hourly`; `server_extras` gains
`traffic_mode` (default `'both'`) and `warn_pcts` (default `'[80,95]'`).
kv keys `traffic_state` (counter state) and `host_traffic` (host settings).
Backups carry them; older backups migrate on restore.

### Migration (user_version 15)

v0.17: `rule_profiles` gains `"groups"` (JSON array of `ProfileGroup`,
default `'[]'`). Backups carry it; older backups migrate with no groups.

### Migration (user_version 16)

v0.19: `rule_profiles` gains `geoip_no_resolve INTEGER NOT NULL DEFAULT 0`
(`RuleProfile.geoipNoResolve`). Backups carry it; older backups migrate
with it off.

### Migration (user_version 17)

v0.20: `devices` gains `rule_profile_id INTEGER` (`Device.ruleProfileId`,
NULL = none). Backups carry it; older backups migrate with none.

### Migration (user_version 18)

v0.21: `relays` gains `nat_ports TEXT NOT NULL DEFAULT '[]'` (`Relay.natPorts`,
`[]` = a normal server). Backups carry it; older backups migrate with `[]`.

### Migration (user_version 19)

v0.25: new tables `request_log` and `request_ignored`; kv key `request_log`
(settings). Backups carry the settings and the ignored sites, never the log.

### Migration (user_version 20)

v0.27: `relays` gains `ssh_via_id INTEGER` (`Relay.sshViaId`, NULL = log in
directly). Backups carry it; older backups migrate with none.

### Migration (user_version 21)

v0.28: `relays` gains `sub_port INTEGER NOT NULL DEFAULT 0` (`Relay.subPort`,
0 = none chosen yet) and `sub_key TEXT NOT NULL DEFAULT ''` (the server key of
the 订阅中转 inbound), `sub_hash TEXT NOT NULL DEFAULT ''` (fingerprint of the
订阅中转 on the server) and `sub_dests TEXT NOT NULL DEFAULT '[]'` (JSON, where
subscribers dialled an exit at its last deploy); the API returns none of these
three. Backups carry them; older backups migrate with none.

### Migration (user_version 22)

v0.29: `relays` gains `sub_fwd TEXT NOT NULL DEFAULT '[]'` (JSON,
`Relay.subFwd`: the 转发端口 of the last deploy; elements with `"kept": true`
are ports kept for forwards that deploy left out, not in `subFwd`). Backups carry it; older
backups migrate with none, and the relays get their forwards with the next
deploy (done by itself at start where subscribers need them).

### Migration (user_version 23)

v0.29: `relays` gains `port_range TEXT NOT NULL DEFAULT ''`
(`Relay.portRange`, 放行的端口区间). Backups carry it; older backups migrate
with none (ports picked at random as before).

### Migration (user_version 24)

v0.29: `relays` gains `keep_direct INTEGER NOT NULL DEFAULT 1`
(`Relay.keepDirect`, 保留直连节点). Existing servers migrate with it **on**:
after the upgrade, subscriptions of exits behind a relay also list each node
as it is, named `"<node> · 直连"`. Turn it off per server to drop them.
Backups carry it; older backups migrate with it on.

### Migration (user_version 25)

v0.29: `subscribers` gains `ipv6_proxy INTEGER NOT NULL DEFAULT 0`
(`Subscriber.ipv6Proxy`, 我的网络有 IPv6). Backups carry it; older backups
and existing subscribers migrate with it off (the subscriptions stay as
before).

### Migration (user_version 26)

v0.30: `nodes` gains `direct_twin INTEGER NOT NULL DEFAULT 0`
(`Node.directTwin`) and the unique index `nodes_server_inbound` becomes
`(server_id, server_inbound, direct_twin)`. The migration creates the direct
twins of every exit that has `viaRelayId` and `keepDirect` (so after the
upgrade the 节点 page shows a 「· 直连」 node next to each node behind a
relay; the gateway config changes once). Backups carry the column; older
backups migrate the same way.

### Migration (user_version 27)

v0.31: `relays` gains `via_extra TEXT NOT NULL DEFAULT '[]'`
(`Relay.viaExtraIds`, a JSON array of relay ids, 额外中转) and `nodes` gains
`via_twin INTEGER NOT NULL DEFAULT 0` (`Node.viaTwin`: the id of the extra
relay of a relay variant, 0 = not one); the unique index
`nodes_server_inbound` becomes `(server_id, server_inbound, direct_twin,
via_twin)`. No data changes: every exit starts without extra relays, so
node ids, names, configs, subscriptions and relay hashes stay as they were
(nothing is redeployed). Backups carry both columns; older backups migrate
with no extra relays.

### Migration (user_version 28)

v0.31: `subscribers` gains `pick_nodes INTEGER NOT NULL DEFAULT 0`
(`Subscriber.pickNodes`) and there is a new table `subscriber_nodes
(subscriber_id → subscribers ON DELETE CASCADE, node_id → nodes ON DELETE
CASCADE, PRIMARY KEY (subscriber_id, node_id))` with an index on `node_id`
(`Subscriber.nodeIds`; a deleted node leaves the list by itself). No data
changes: every subscriber keeps `all_servers` / `subscriber_servers`, so hop
users, forwards, exit users, hashes and subscription bytes stay as they were
(nothing is redeployed). Backups carry the table; older backups migrate with
no subscriber in 选择节点.

### Migration (user_version 30)

v0.33 家到服务器的延迟: a new table `server_ping_rounds (id INTEGER PRIMARY KEY,
relay_id, at /* unix ms */, key /* the target */, ms /* -1 none */, sent,
lost, err, relay_ms /* -1 unknown */, manual)` with an index on
`(relay_id, at)`: every latency round of the last 24 h (a few rows per
server per hour), pruned to 25 h and to existing servers every round. No
foreign key: deleted servers' rows go with the next round. (user_version 29
is the v0.32 设备专用规则方案 migration.) No data changes. Backups carry the
table; older backups start with an empty history.

## 待处理请求 (v0.25)

Sites of the chosen devices that no rule matched, that a rule blocked or that
could not be reached. They are read from sing-box's log stream (Clash API
`/logs`), which needs no change to its config. Off by default. Rows go 7 days
after the site was last seen; at most 5000 hosts and
1000 bare IPs are kept (1500 and 300 per device).

**GET /api/requests** → 200
```json
{
  "settings": {"enabled": true, "deviceIds": [1], "unknown": false},
  "reading": true,
  "sites": [{
    "deviceId": 1, "deviceName": "iPad", "kind": "unmatched", "site": "example.com", "isIp": false,
    "hits": 3, "firstSeen": "RFC3339", "lastSeen": "RFC3339", "source": "10.0.0.8", "outbound": "direct",
    "rule": "", "error": "", "hostCount": 2,
    "hosts": [{"host": "www.example.com", "port": 443, "network": "tcp", "ip": "93.184.216.34", "hits": 2, "lastSeen": "RFC3339"}],
    "category": {"name": "builtin-cn", "label": "国内网站与游戏下载", "suggest": "direct"}
  }],
  "truncated": false,
  "ignored": ["example.net"]
}
```
- `reading`: sing-box's log stream is connected and 待处理请求 is on. (v0.32: the same stream is also read for the 连接 page's 请求日志 alone — see "Connections" —; `reading` stays `false` then.)
- `deviceId` 0 = 其他设备 (LAN clients of the 旁路由 that are no device; `unknown` in the settings).
- `kind`: `unmatched` | `blocked` | `failed` (only from the second failure on; the queries of one DNS lookup count once; a site whose unmatched connections all failed is listed as failed only).
- `site` is the registrable domain of the hosts, or the IP. `outbound` `""` = the default exit with 备用节点. `rule`: the category, rule set or condition that matched (blocked, failed). `category`: the built-in category the site belongs to.
- Latest first, at most 500 sites and 200 bare IPs (`truncated`), 20 hosts each.
- Sites blocked by a rule made here are left out.

**PUT /api/requests/settings** `{"enabled","deviceIds","unknown"}` → `{"settings"}`. Rows no longer covered are deleted at once. 400 when enabled for nobody.

**POST /api/requests/ignore** `{"sites":["example.com"]}`: not recorded any more, rows deleted. **DELETE /api/requests/ignore/{site}** undoes it.

**DELETE /api/requests** (`?kind=…` for one kind only) empties the list.

**POST /api/requests/inspect** `{"deviceId","host"}` → `{"host","now","ip","dnsError","china","category","scopes"}`
- `now`: what the rules say today (`ExplainResult`). `china`: whether the resolved `ip` is a Chinese one, null = unknown.
- `scopes`: the lists a rule can go into, `{"scope":"profile|device|global","id","name","devices":[names],"subscribers":n,"categories":[{"name","label","outbound"}]}`. `categories` are the built-in ones with an enabled rule there; `outbound` is a subscription target in the profile scope.

**POST /api/requests/rules** `{"dryRun":false,"items":[{"deviceId","kind","host","exact","scope","category","target"}]}` (1-100 items)
- `exact`: only that name, else with its subdomains. Either `category` (the site goes where that rule sends it) or `target` (an exit, a subscription target in the profile scope).
- All lists are checked, saved together and applied once; `dryRun` only returns the changes.
- → `{"changes":[{"scope","id","name","devices","subscribers","items":[{"item","host","exact","note","outbound","warning"}]}],"apply"}`. `item` is its index in the request, `note` is that of the rule the site is in; `warning` is set when another rule still decides first or the device opted out of that global rule. The order of the items does not matter.
- Where it goes: 「待处理请求」 at the end of the list for a site nothing matches, 「待处理请求（优先）」 at the top (global: 前置) for one another rule decides (blocked, or failed although a rule not made here matches it), 「补充：<分类>」 directly before the rule of a category. A second decision about the same site replaces the first (who opted out of that global rule stays out). Among these rules a subdomain with an exit of its own stays before its site, whichever was decided first. Rules made elsewhere are never moved, and an unmatched site always goes after them.
- 400 with `problems` (nothing is saved) when an item is not valid any more, or when two items give one site different exits in the same list.

## Connections (v0.32 连接 page)

Which connection uses the upload / download right now (连接), the ones that
ended (已结束), and every request sing-box routed (请求日志) — like Clash
Verge's Connections and Logs pages. Admin session required, like the rest of
the API.

Where the data comes from:

- **连接** is the body the activity poller already reads from the Clash API
  `GET /connections` (no second poller). It runs every 10 s; while the page
  asks (`GET /api/connections`) every **1 s**. Each ask renews a **60 s
  lease**; the cadence falls back to 10 s about a minute after the last ask.
  Requests never poll themselves (a lease that starts wakes the poller).
- **已结束**: a connection id that was in one poll and is gone in the next
  becomes a row with its last known totals. `end` is the poll that noticed
  when the two polls are at most 2 s apart (the page is open); with the 10 s
  background cadence it is the middle between the last poll that saw it and
  the one that did not (at most half an interval off); after a failed poll
  it is the last poll that saw it alive.
- **请求日志** is read from sing-box's log stream (Clash API
  `/logs?level=debug`), by the one reader 待处理请求 uses. It runs while
  待处理请求 is on, while background recording is on, or while the 连接 page
  asked within the lease (any of the GETs below); a reader nobody wants any
  more stops within 5 s. Opening the page never restarts a reader that runs
  (no line or pending state is lost).
- 已结束 and 请求日志 are recorded while the page is open, and in the
  background unless switched off (`PUT /api/connections/settings`). The live
  tabs read bounded memory rings that a restart clears: 已结束 keeps the last
  2000 rows of the last hour, 请求日志 the last 5000 lines. With 长期保存 on
  (the default) every recorded row is also appended, at the same moment, to
  day files under `<data>/logs/connections/` (`closed-YYYY-MM-DD[.N].jsonl`,
  `requests-YYYY-MM-DD[.N].jsonl`; the server's local date; a day continues
  in a numbered part past 64 MB (an eighth of 最多占用 when that is
  smaller); past days are gzip-compressed in the background; kept 7 days and
  at most 512 MB over every file — whichever limit is reached first, the
  oldest files go first; writing pauses while the data dir's filesystem has
  less than 1 GB or 10 % free and resumes by itself at 1.25 GB and 12 %;
  never part of a backup). Rows go through a bounded queue (4096 rows) to
  one writer; a full queue drops the row and counts it (`dropped`).
  Switchyard's own log lines never contain a host or any other row content
  (sing-box's own error lines in the same service log, e.g. a failed
  connection, can name one). See "长期保存" below.

Limits (say so in the UI):

- Only traffic through this host is visible (proxy port and 旁路由); a phone
  that uses subscription nodes connects to the servers directly.
- Devices, not apps or processes.
- A connection that opens and closes between two polls is missing from 连接
  and 已结束 (it is still in 请求日志, without bytes).
- Speeds are averages over the poll interval; the bytes a connection moved
  between the last poll and its close are not counted in its row.
- sing-box drops log lines for a slow reader, and none are read while the
  stream reconnects (sing-box restarted): 请求日志 can miss requests.
- `failed` in 请求日志 covers only connections this host could not open (DNS
  lookup, dial on 直连 or to the node / first relay). When the node or the
  exit server cannot reach the site, sing-box here does not see it: the row
  stays "routed to <node>".

### Row fields (连接 and 已结束)

```json
{
  "id": "6c2bd5d4-5d3c-4a43-9a5e-0f1f4b8b2c11",
  "device": {"id": 3, "name": "手机"},
  "sourceIp": "10.0.0.5",
  "path": "proxy",
  "network": "tcp",
  "host": "a.example.com",
  "ip": "93.184.216.34",
  "port": 443,
  "ruleLabel": "网站 example.com · 端口 443",
  "rule": "network=tcp auth_user=dev-a domain_suffix=example.com port=443 => route(node-7)",
  "route": {"kind": "node", "ref": "node:7", "nodeId": 7, "relayId": null, "name": "东京",
            "viaId": 2, "viaName": "香港中转", "text": "东京 经 香港中转",
            "tag": "node-7", "chains": ["node-7"]},
  "start": "2026-12-06T10:00:00Z",
  "durationSec": 42,
  "up": 300, "down": 5000,
  "upRate": 100, "downRate": 2000
}
```

- `device`: `{id, name}` (current name; a deleted device keeps the name it
  had; names are read without the request's context and a store error keeps
  the names read before) or `null` (a LAN client of the 旁路由 that is no device, or traffic
  that cannot be attributed). Attribution is exactly that of
  `GET /api/devices/activity`: the rule's `auth_user` on the proxy port; the
  source address / MAC on the 旁路由.
- `sourceIp`: the client address (`""` = unknown). `path`: `proxy` (proxy
  port), `gateway` (旁路由) or `other` (the 旁路由 DNS fallback listener).
- `network`: `tcp` | `udp`. `host`: the name the client asked for or that
  was sniffed (`""` = only the address is known), at most 253 characters.
  `ip`: the destination address (`""` = not resolved yet). `port`: `0` =
  unknown.
- `rule`: the matched rule as sing-box prints it (at most 400 characters).
  `ruleLabel`: the same in words — `默认出口` for the source's fallback rule
  (or sing-box's `final`); `不让代理用户访问本机` for the panel's own loopback
  guard of the proxy port (no `auth_user`, `domain=localhost`,
  `ip_cidr` with `127.0.0.0/8`); else the rule sets by their labels (`国内网站`,
  `geosite:cn`), `网站 <domains>`, `IP <cidrs>`, `端口 <ports>`, `协议 <p>`,
  joined with ` · `; a rule with nothing of these: `TCP` / `UDP` or the raw
  condition (80 characters).
- `route` (线路): `kind` `node` | `relay` (a server used as the exit) |
  `direct` | `block` | `other` (a 备用节点 group whose member is unknown, or an
  unknown tag). `ref`: `node:<id>` | `relay:<id>` | `direct` | `block` |
  `other` — the value of the `route` filter. `nodeId` / `relayId`: set for
  that kind, else `null`. `name`: the node / server name, `直连`, `拦截`,
  `备用节点组`, `其他`, `未知`, or `已删除的节点 #<id>` / `已删除的服务器 #<id>`
  (then `missing: true`, otherwise omitted: don't link it).
  `viaId` / `viaName`: the server a node is dialled through (经 X; `viaName`
  `#<id>` when it is gone), `viaId` `null` when direct. `text`: `name`, plus
  ` 经 <viaName>`. `tag`: sing-box's outbound tag. `chains`: the Clash API
  chains (at most 4, 64 characters each; omitted when empty).
- `start`: when sing-box opened it (first seen when sing-box does not say).
  `durationSec`: whole seconds from `start` to now (已结束: to `end`).
- `up` / `down`: bytes so far (已结束: the last known totals).
  `upRate` / `downRate`: bytes/s since the previous poll of the same
  connection; `null` on the first poll that saw it (not 0), and always
  `null` in 已结束.

### `GET /api/connections`

Query (all optional): `device` (`<id>` or `none` = no device), `route` (a
`ref`), `network` (`tcp` | `udp`), `q` (case-insensitive substring of host,
ip, sourceIp, device name or the target `host:port` / `[v6]:port`, ≤ 200
bytes), `sort` (`downRate` default | `upRate` | `down` | `up` | `duration` |
`start`), `order` (`desc` default: biggest / longest / newest first; `asc`),
`limit` (default 1000, max 5000; `0` = only totals, facets and `top`, for
the summary tiles), `fast=0` (read without the 1 s lease; the page lease is
still renewed). Rows without a rate (`null`) sort last in either order;
equal values by `start` (older first), then `id`, so the order is the same on
every poll. The filters run over every tracked connection, not only the
`limit` rows sent; rows are built only for what is sent. 400 on a bad value.

```json
{
  "available": true,
  "polledAt": "2026-12-06T10:00:42Z",
  "intervalSec": 1,
  "recording": true,
  "totals": {"count": 2, "tcp": 1, "udp": 1, "up": 310, "down": 5010, "upRate": 100, "downRate": 2000},
  "top": {"device": {"id": 3, "name": "手机"}, "sourceIp": "", "downRate": 2000, "upRate": 100, "count": 2},
  "facets": {
    "devices": [{"value": "3", "label": "手机", "count": 2}],
    "routes": [{"value": "node:7", "label": "东京 经 香港中转", "kind": "node", "count": 1},
               {"value": "direct", "label": "直连", "kind": "direct", "count": 1}],
    "networks": {"tcp": 1, "udp": 1}
  },
  "matched": 2,
  "truncated": false,
  "connections": [ /* rows */ ]
}
```

- `available:false` with `reason` (and no rows) before the first poll
  (`正在读取连接…`), when sing-box / the Clash API does not answer
  (`读不到 sing-box 的连接列表（…）`) or is not configured (`sing-box 没有运行`).
- `totals`: all live connections, before filters (`upRate` / `downRate`: the
  sum of the known rates; `tcp` / `udp`: how many of each). `matched`: rows
  after filters, before `limit`. `truncated`: `limit` cut rows, or the poll
  had more than 8192 connections: then the 8192 that moved the most bytes are
  tracked (the rest are left out of every list, and never taken for ended).
- `top`: the device moving the most bytes now (down + up rate) over every
  connection, `null` when nothing moves. `device` `null` → a client with no
  device, by `sourceIp`.
- `facets`: the filter choices with counts. `devices` (`value` a device id or
  `none`, label `未添加的设备`) and `routes` (`value` a `ref`, `label` the
  route `text`, `kind`) over every live connection; `networks` over the ones
  the `device` / `route` / `q` filters keep (for the 协议 counts). Biggest
  count first.
- `intervalSec`: the poll interval in effect (1 while the lease is live).
- `recording`: the background-recording switch.

### `GET /api/connections/closed` · `DELETE /api/connections/closed`

Query: `device`, `route`, `network`, `q` as above; `since` (a `seq`: only
newer rows), `epoch` (the `epoch` of the answer the rows came from),
`limit` (default 500, max 2000). Renews the page lease (not the 1 s one).

```json
{
  "recording": true,
  "epoch": "812d6fe5f537",
  "count": 1,
  "lastSeq": 1,
  "reset": false,
  "truncated": false,
  "rows": [{ "seq": 1, "end": "2026-12-06T10:00:46Z", /* row fields */ }]
}
```

- Newest first. `seq` grows by one per row and is never reused while the
  process runs (clearing keeps counting). Poll with `since=<lastSeq>` to get
  only new rows, and pass the `epoch` you got. `epoch` is random per process:
  `reset:true` when the given `epoch` differs (Switchyard restarted, also
  when its new `seq` has already passed your cursor) or `since` is ahead of
  `lastSeq` — the rows are then the whole list; drop what you had.
- `count`: rows kept (last hour, before filters and `since`). `truncated`:
  more rows matched than `limit`.
- `DELETE` → `{"cleared": n}`.

### `GET /api/requests/log` · `DELETE /api/requests/log`

Query: `result` (`proxy` | `direct` | `block` | `failed`), `device`, `route`,
`network`, `q` as above; `since`, `epoch`, `limit` (default 500, max 5000). Renews the page lease
(the log is read while it is live, also with background recording off).

```json
{
  "recording": true,
  "epoch": "812d6fe5f537",
  "reading": true,
  "count": 5,
  "lastSeq": 5,
  "reset": false,
  "truncated": false,
  "rows": [{
    "seq": 5, "time": "2026-12-06T10:00:41Z",
    "device": {"id": 3, "name": "电脑"}, "sourceIp": "10.0.0.5",
    "network": "tcp", "host": "down.example.org", "ip": "", "port": 443,
    "ruleLabel": "网站 example.org", "rule": "auth_user=dev-a domain_suffix=example.org",
    "result": "failed",
    "route": {"kind": "direct", "ref": "direct", "nodeId": null, "relayId": null, "name": "直连",
              "viaId": null, "text": "直连", "tag": "direct"},
    "error": "对方拒绝连接", "errorDetail": "dial tcp: connection refused"
  }]
}
```

- One row per decision sing-box logged: `proxy` (routed to a node / server),
  `direct`, `block` (any reject: a site rule, a port / protocol rule or the
  source's fallback), `failed` (the connection could not be opened; `error`
  in words, `errorDetail` as sing-box said it, ≤ 300 characters). A failed
  request has two rows: where it was routed, then the failure. A request the
  client gave up on, sing-box's DNS hijack and the clients' own DNS queries
  are not listed. `rule` has no ` => action` part here.
- `device` is attributed from the log lines: the rule's `auth_user`, else the
  proxy user sing-box names on the inbound line (`[pc] inbound connection
  to …`: a rule that names nobody, like the loopback guard), the rule's MAC
  or the one address of a device; a 旁路由 (tun) request else by the client
  address like the activity poller. Proxy-port requests are never
  attributed by address. `null` otherwise. `ip` / `port` may be empty / 0 when the log does not say.
- `reading`: the log stream is connected now. `count`: lines kept. `seq`,
  `since`, `epoch`, `reset`, `truncated` as for 已结束. Newest first.
- `DELETE` → `{"cleared": n}`.

### `DELETE /api/connections/{id}` · `POST /api/connections/close`

Close connections through the Clash API (`DELETE /connections/{id}`); the
device usually reconnects. The next poll moves them to 已结束 (the poller is
woken).

- `DELETE /api/connections/{id}` → `{"closed": 1}`. 400 `无效的连接 id`
  (not 1-64 letters, digits, `-`); 404 `这条连接已经结束` (not in the last
  poll); 503 `{"code": "singbox_down"}` when no Clash API is configured or
  the last poll could not read the list (sing-box restarting: its ids may be
  gone, and it answers 204 for an unknown id too); 502
  `{"code": "close_failed", "error": "断开失败：…"}` when sing-box does not
  answer or refuses.
- `POST /api/connections/close` `{"ids": ["…", …]}` (1-500 ids, duplicates
  ignored; for 断开筛选出的全部) → `{"closed": n, "failed": n, "missing":
  [ids not in the last poll]}`. 400 on an empty / too long list or a bad id;
  502 `close_failed` when none could be closed and some failed; 503 as above.

### `GET /api/connections/settings` · `PUT /api/connections/settings`

```json
{"record": true, "history": true, "historyDays": 7, "historyMaxMB": 512}
```

- `record` (后台记录): record 已结束 and 请求日志 in the background, also while
  the page is closed. Turning it off stops the background recording (and the
  log reader unless 待处理请求 or an open page needs it); rows already kept
  in memory stay until 清空 or a restart.
- `history` (长期保存): also append every recorded row to the day files (see
  "长期保存"). Off: nothing more is written; the files stay until they age
  out, exceed the size limit or are deleted (`DELETE /api/connections/history`).
- `historyDays` (保留天数, 1-30, today included) and `historyMaxMB` (最多占用,
  64-4096, over every log file, compressed sizes count).

All four have defaults (`{true, true, 7, 512}`); stored together in the kv
table (`connection_log`; a stored value without the 长期保存 fields reads
them as the defaults). The settings are in the database, so they travel
with a backup; the log files do not. `PUT` takes any subset of the four and
keeps the rest; none of them → 400 `缺少 record`. Out of range → 400 with
`problems`: `保留天数要在 1-30 天之间`, `最多占用要在 64-4096 MB 之间`
(non-integers are a JSON error). It answers with the stored four. Lowering
a limit deletes at once (the answer comes after that ran). PUTs are
applied one at a time (read, merge, save, hand to the log), so two quick
PUTs of different fields both stick.

At startup the log files are not touched (no writing, no retention) until
these settings have been read from the database; while they cannot be read
it retries (1 s, doubling to 30 s) and `GET /api/connections/history` says
`state: "starting"`. A successful `PUT` also starts it.

### 长期保存 (v0.32): `GET /api/connections/history`

The state of the day files.

```json
{
  "available": true,
  "enabled": true,
  "state": "writing",
  "pausedReason": "",
  "pausedSince": null,
  "error": "",
  "keepDays": 7,
  "maxMB": 512,
  "today": "2026-12-06",
  "dir": "/var/lib/switchyard/logs/connections",
  "dropped": 0,
  "notSaved": 0,
  "usage": {"bytes": 48234567, "days": 5, "files": 11, "oldest": "2026-12-02"},
  "disk": {"known": true, "freeBytes": 21800000000, "totalBytes": 31000000000, "minFreeBytes": 1073741824, "minFreePct": 10},
  "days": [
    {"date": "2026-12-06", "today": true,  "closedBytes": 812345, "requestsBytes": 3456789, "bytes": 4269134, "files": 2, "compressed": false},
    {"date": "2026-12-05", "today": false, "closedBytes": 120456, "requestsBytes": 801234,  "bytes": 921690,  "files": 2, "compressed": true}
  ]
}
```

- `state`: `writing` | `off` (`history` false) | `paused` (`pausedReason`
  `disk_low` — less than 1 GB or 10 % free on the data dir's filesystem,
  resumes by itself at 1.25 GB and 12 % — or `write_error`, `error` a short
  OS error with the file name only; a minute later a small check file is
  written and fsynced, and when that works writing resumes, rows or not) |
  `starting` (not started yet: reading the settings, or the startup repair
  of the files) | `unavailable` (no data dir: `available:false`, `days: []`,
  zeros). `pausedSince`: when the pause began (kept across write retries).
  Free space is read on Linux (`f_frsize` units), macOS and FreeBSD;
  elsewhere `disk.known` is false and only 最多占用 limits the files.
- `today`: the server's local date (the day boundary of the files).
- `dropped`: rows not saved because the writer fell behind (queue full);
  `notSaved`: rows not saved while paused. Both count from this start of
  Switchyard.
- `usage`: every log file (`oldest` `null` when there is none). `days`:
  newest first, only dates with at least one file; sizes are on-disk bytes;
  `compressed`: every file of that day is gzip'd.
- `disk`: free / total bytes of the data dir's filesystem now (`known:false`
  when it cannot be read: writing goes on then) and the pause thresholds.
- Cheap (a directory listing and statfs). Renews the page lease (not the
  1 s one): the 连接 page polls it every 15 s, also while it shows a saved
  day.

### 长期保存: a saved day — `GET /api/connections/closed?date=` · `GET /api/requests/log?date=`

With `date=YYYY-MM-DD` both list endpoints read that day's files instead of
memory (today's date reads today's file, the rows of the last second
flushed first; the "今天（已保存的全部）" view). Without `date` the answers
are exactly as above (not one field added or removed).

Query: `date` (strict; 400 `日期无效`), the filters `device`, `route`,
`network`, `q` (both) and `result` (请求日志) as above, `cursor` (the
`nextCursor` of the page before; 400 `cursor 无效`), `limit` (default 200,
max 1000). `since` / `epoch` are ignored. It renews the page lease (not the
1 s one).

```json
{
  "date": "2026-12-05",
  "rows": [{"seq": 68719476837, "end": "2026-12-05T21:14:03Z", "upRate": null, "downRate": null, "...": "row fields"}],
  "nextCursor": "0-1048576",
  "stopped": "",
  "scannedBytes": 2097152,
  "damaged": false,
  "gone": false,
  "facets": {
    "devices": [{"value": "3", "label": "手机"}, {"value": "none", "label": "未添加的设备"}],
    "routes":  [{"value": "node:7", "label": "东京 经 香港中转", "kind": "node"}, {"value": "direct", "label": "直连", "kind": "direct"}]
  },
  "utcOffsetMin": 480
}
```

- Rows have the shape of the live rows, newest first, filtered on the
  server. `seq`: unique within the day and kind, larger = later in the file
  (not comparable to the live `seq`). 已结束 rows have `end`,
  `durationSec` = end − start and `upRate` / `downRate` `null`.
- Names are the ones the row was written with: `device.name`, `route.name`,
  `route.viaName`, `ruleLabel` (when the names could not be read at write
  time they were left out, and the current ones are shown). `device.missing: true` when that device is
  deleted now (show the name without a link); `route.missing: true` when the
  node / server is deleted now (the stored name is still shown). The filters
  compare the stored values (`device` id, `route` ref, …).
- `nextCursor`: `""` when nothing older is left. `stopped`: `"time"` |
  `"bytes"` when one call's scan budget (3 s / 256 MB of uncompressed
  lines) ran out before the page was full — call again with `nextCursor`
  (「继续查找」); no row is skipped or repeated. `scannedBytes`: how much this
  call looked at. `damaged`: an unreadable piece of a file was skipped.
  `gone`: the cursor's file was deleted meanwhile (retention / 清空); the
  older files follow. Building the index of a compressed part also counts
  against the time budget (it is not started once the budget is spent, and
  stops when it runs out); the cursor then points at the end of that part.
- `utcOffsetMin`: the server's UTC offset at noon of that day; the page
  shows the day's times on that clock (the one that cut the day). The page
  lists at most 5000 rows of a day, then asks to narrow the filters.
- `facets`: the device / 线路 choices seen in the rows this call read
  (before the filters; no counts; at most 200 each). Union them per day.
- At most 2 reads run at once; a third waits up to 2 s, then 503
  `{"code": "busy", "error": "正在读取别的记录，稍后再试"}`. A day without
  files, or no data dir: 200 with `rows: []`.

### 长期保存: `DELETE /api/connections/history[?date=YYYY-MM-DD]`

- Without `date`: deletes every log file (today's open ones included; the
  writer starts a new file with the next row), drops rows still queued,
  stops a running compression, **and clears the in-memory 已结束 and
  请求日志** (like the two `DELETE`s above; `seq` keeps counting). The free
  space is read again at once: a `disk_low` pause that ended resolves
  `connlog_paused` (one that goes on keeps it).
- With `date`: that day's files of both kinds (today allowed). Memory is
  left alone.
- → `{"files": 11, "bytes": 48234567}` (files and on-disk bytes deleted).
  400 `日期无效`; no data dir → `{"files": 0, "bytes": 0}`.

### 长期保存: files

`<data>/logs/connections/` (0700; files 0600): `closed-YYYY-MM-DD[.N].jsonl`
and `requests-YYYY-MM-DD[.N].jsonl`, `.gz` once the day is over (a
multi-member gzip, members of about 1 MB of whole lines; `zcat` reads it as
one file). Part 0 has no number; a part continues in the next before it
would pass 64 MB, or an eighth of `historyMaxMB` when that is smaller (at
least 1 MB). A row goes into the file of its own local date (a row from just
before midnight written just after can sit at the top of the next day's
file), never into an older day than the newest one written: a clock stepped
back across midnight keeps writing to the new day's file, and a day the
compressor has queued is never reopened (a clock that was more than a day
ahead and is put right closes those future files; rows go to today again,
in a new part). Compression writes `….jsonl.gz.tmp`, fsyncs, then — only
if the plain file is still closed and as long as what was copied, else the
copy is dropped and done again — renames, then removes the plain file; a
crash at any step loses and duplicates nothing (startup removes leftover
`.tmp` files and a plain file next to its `.gz`, and cuts a half-written
last line; reopening a part after a write error cuts it too). A new day
queues every past plain file for compression, also when no file was open
at midnight (长期保存 off or paused). While writing is paused for low disk,
a past day is still compressed when the copy leaves at least 256 MB free.
Other files in the directory are never touched. One JSON object per line,
`"v": 1`:

```json
{"v":1,"at":"2026-12-06T10:00:41.123Z","res":"failed","err":"dial tcp: connection refused","dev":3,"devName":"电脑","src":"10.0.0.5","net":"tcp","host":"down.example.org","port":443,"rule":"auth_user=dev-a domain_suffix=example.org","label":"网站 example.org","route":{"kind":"direct","ref":"direct","name":"直连","tag":"direct"}}
{"v":1,"id":"6c2bd5d4-5d3c-4a43-9a5e-0f1f4b8b2c11","start":"2026-12-06T09:59:55Z","end":"2026-12-06T10:00:46Z","path":"proxy","up":300,"down":5000,"dev":3,"devName":"手机","src":"10.0.0.5","net":"tcp","host":"a.example.com","port":443,"rule":"network=tcp auth_user=dev-a domain_suffix=example.com port=443 => route(node-7)","label":"网站 example.com · 端口 443","route":{"kind":"node","ref":"node:7","name":"东京","via":2,"viaName":"香港中转","tag":"node-7","chains":["node-7"]}}
```

Retention (every minute, on a new day, after a rotation, a finished
compression, a settings change, and while 长期保存 is off or paused too):
files of days before today − (`historyDays` − 1) are deleted; then, while
all files together are over `historyMaxMB` (a part being compressed counts
once): an open file that alone is over it is closed and deleted (a new part
continues), then the oldest files that are not open by (day, part, kind).
The open files (today's newest part of each kind) are never deleted
otherwise. Age deletion waits when the date jumped more than a day past the
one it used last (a clock far ahead): only after the new date has held for
10 minutes are files deleted by age (a clock put right meanwhile deletes
nothing; startup counts from the newest file's date). Backups never contain `logs/`, a restore
leaves it alone, an upgrade keeps it (`--uninstall --purge` deletes the data
dir with it).

### 长期保存: alert `connlog_paused`

`warn`, ref `connlog`, raised when 长期保存 is on and writing has been
paused for 30 s: `硬盘剩余空间不足（剩余 900.0 MB，共 29.0 GB；少于 1 GB 或不到 10% 时暂停），连接记录暂停保存到硬盘。空出空间后会自动继续。`
or `连接记录写不进硬盘（requests-2026-12-06.jsonl: permission denied），已暂停保存，稍后自动重试。`
Resolved when writing resumes (also right after a `DELETE
/api/connections/history` that freed enough space) or when 长期保存 is
turned off.

Changelog v0.32: the endpoints above; `GET /api/devices/activity`'s
`intervalSec` is 1 while the 连接 page's lease is live; `GET /api/requests`'s
`reading` is only true while 待处理请求 is on. 长期保存: `GET` / `DELETE
/api/connections/history`, the `date=` day mode of `GET
/api/connections/closed` and `GET /api/requests/log`, the `history` /
`historyDays` / `historyMaxMB` settings, alert `connlog_paused`,
`device.missing` and `utcOffsetMin` in day rows, history `state:
"starting"`. No schema migration.
