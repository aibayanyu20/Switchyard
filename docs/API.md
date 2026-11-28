# Switchyard HTTP API (M1)

Base path `/api`. JSON in and out (`Content-Type: application/json`). Field
names and shapes come from `internal/model` (camelCase JSON tags).

## Conventions

- **Auth**: every endpoint except `POST /api/auth/login`, `GET /api/auth/state`
  and `POST /api/auth/setup` needs the `sy_session` cookie (HttpOnly, SameSite=Lax,
  Path=/, 30-day expiry). Missing/invalid → `401 {"error":"未登录"}`.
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
| `POST /api/nodes` | `{"name","source","outbound","enabled"}` | `{"node": Node, "apply"}` — manual node; `outbound` is a sing-box outbound object (no tag) |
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
