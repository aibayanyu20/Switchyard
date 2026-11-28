# Switchyard

Switchyard 是一个自托管的**按设备分流的代理路由器**。

- 你维护一组**节点**（上游代理：VLESS / VMess / Trojan / Shadowsocks / Hysteria2 / TUIC / SOCKS / HTTP / AnyTLS，可粘贴分享链接、订阅内容、Clash YAML 或 sing-box JSON 导入）；
- 每台**设备**（虚拟机、笔记本、容器、CI runner…）有自己的 SOCKS5 / HTTP 用户名和密码、一份**有序规则列表**和一个**默认出口**；
- 控制面（Go）把所有节点和设备编译成**一份** sing-box 配置，作为子进程运行 sing-box；每次修改都会先 `sing-box check`，失败不影响正在运行的配置，并保留最近 50 个配置版本。新增 / 修改 / 导入节点、设备和设置时，会先用 sing-box 校验候选配置，不通过直接返回 400（导入时只丢弃被拒绝的节点并在 `errors` 中列出），不会把坏数据写进数据库；手填节点不允许 `detour` / `domain_resolver` 字段（标签由系统生成）。

所有设备共用一个 sing-box `mixed` 入站（同一端口同时支持 SOCKS5 和 HTTP 代理），按用户名区分设备。

## 快速开始

### Docker Compose（推荐）

```bash
git clone <repo> switchyard && cd switchyard
export SWITCHYARD_ADMIN_PASSWORD='换成你的管理密码'   # 仅首次启动且未设置密码时生效
docker compose up -d --build
```

- 管理界面：`http://<服务器IP>:8880`
- 代理端口：`1080`（在“设置”中可改）
- 数据目录：`./data`（`switchyard.db` 和 `sing-box/` 工作目录）

compose 使用 `network_mode: host`，代理端口和管理端口直接监听在宿主机上。

### 从源码构建

需要 Go 1.26+、Node 22 + pnpm，以及 sing-box 1.12+（推荐 1.14.6）。

```bash
make web      # 构建前端并拷贝到 internal/webui/dist
make build    # 生成 bin/switchyard（前端已嵌入）
SWITCHYARD_ADMIN_PASSWORD='...' ./bin/switchyard -data ./data
```

命令行参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-listen` | `0.0.0.0:8880` | 管理界面 / API 监听地址 |
| `-data` | `./data` | 数据目录 |
| `-sing-box` | 在 `PATH` 中查找 | sing-box 可执行文件路径 |
| `-clash-api` | `127.0.0.1:9090` | sing-box Clash API 地址（仅回环，用于测速） |
| `-v` | 关 | 调试日志 |

开发模式：一个终端 `go run ./cmd/switchyard -data ./data`，另一个终端 `cd web && pnpm dev`（Vite 会把 `/api` 代理到 `:8880`）。

> 没有安装 sing-box 时，Switchyard 仍可运行，配置会生成并记录为 `skipped`，但不会生效。

## 设备如何接入

在“设备”页新建设备后会得到用户名和密码（密码留空则自动生成 16 位）。假设服务器地址为 `192.168.10.2`、端口 `1080`：

**SOCKS5（推荐 `socks5h`，让域名在服务器端解析，域名规则才能可靠命中）**

```bash
curl -x socks5h://vm-01:密码@192.168.10.2:1080 https://ifconfig.me
```

**HTTP 代理**（同一端口）

```bash
curl -x http://vm-01:密码@192.168.10.2:1080 https://ifconfig.me
```

**整个 shell 走代理**

```bash
export ALL_PROXY=socks5h://vm-01:密码@192.168.10.2:1080
# 只认 HTTP 代理的程序：
export HTTP_PROXY=http://vm-01:密码@192.168.10.2:1080
export HTTPS_PROXY=$HTTP_PROXY
export NO_PROXY=localhost,127.0.0.1
```

密码不能包含 `:` 和 `@`（否则无法放进 URL）。设备被禁用后其用户会从入站移除，连接将认证失败。

## 检测连接与订阅导入

- **检测连接**：设备详情里的“检测连接”会让服务器用**这台设备自己的用户名和密码**，经本机代理端口访问“设置 → 出口检测地址”（默认 `https://www.cloudflare.com/cdn-cgi/trace`），返回出口 IP、地区和走的出口；失败时会给出原因（密码不对、sing-box 未运行、被规则拦截、节点连不上、超时）。对应 `POST /api/devices/{id}/check`。
- **订阅链接导入**：导入节点时可以直接粘贴订阅网址（`{"url": "https://…"}`），服务器直接下载（不经过节点），User-Agent 取“设置 → 订阅 User-Agent”（默认 `clash.meta`），20 秒超时、最多 5 次跳转、最大 5 MB；会解析 `subscription-userinfo` 头显示已用 / 总流量和到期时间。来源留空时用订阅网址的域名。
- **服务器地址**：`GET /api/system/addresses` 列出本机网卡地址，用于一键填写“公网地址”。

## 规则语义

每台设备的规则**从上到下匹配，第一条命中即生效**；都不命中时走设备的默认出口。出口可以是 `direct`（服务器直连）、`block`（拒绝）或某个节点。

一条规则内部：

- **目标条件**（域名 / 域名后缀 / 域名关键字 / 域名正则 / geosite / geoip / IP 段）之间是 **或**；
- **端口 / 端口范围**之间是 **或**，并与目标条件 **且**；
- **网络类型**（tcp / udp）与以上所有条件 **且**；
- 空的类别忽略；一条条件都没有的规则无效。

域名后缀 `openai.com` 同时匹配 `openai.com` 和 `*.openai.com`。端口范围写作 `1000:2000`、`:3000`、`4000:`。geosite / geoip 名称来自 SagerNet 的 sing-geosite / sing-geoip 规则集（如 `cn`、`netflix`、`private`），首次使用时由 sing-box 下载（下载地址与下载出口在“设置”中配置）。

**注意：`IP 段` 和 `geoip` 只对目标本身是 IP 的连接生效。** Switchyard 不会为了匹配 IP 规则而去解析域名——客户端用 `socks5h://` 或 HTTP 代理发来的域名请求，只会被域名类条件匹配。若客户端自己先解析再发 IP（如 `socks5://`），sing-box 会嗅探 TLS SNI / HTTP Host 恢复域名，此时域名规则和 IP 规则都可能命中。“规则测试”功能会把这类不确定的情况标出来。嗅探只对 IP 目标进行：目标是域名时，按客户端请求的域名匹配，不会被伪造的 Host / SNI 绕过。

**安全：** 所有设备访问路由器本机（`localhost`、`127.0.0.0/8`、`::1`，以及代理监听 IP、Clash API IP）一律拒绝，先于任何设备规则。注意：解析到回环地址的其它域名不在此列（服务端不做 DNS 解析）；代理监听 `0.0.0.0` / `::` 时，本机的 LAN 地址也不在此列——管理面板请只监听回环或可信网卡。

## 路线图

- **M1（当前）**：节点导入与管理、设备 + 有序规则、单份 sing-box 配置编译 / 校验 / 回滚、配置版本、测速、规则测试器。
- **M2**：订阅（定时更新、过滤、去重）；节点组（手动选择 / 自动测速 / 故障转移，成员支持正则）；总览页显示每设备实时速率、今日流量、活动连接。
- **M3**：更多接入方式——透明网关（tproxy，按 IP / MAC 识别设备）、WireGuard 接入（面板生成 peer 配置和二维码）；规则模板与继承。
- **M4**：流量历史（按设备、按节点）、配置导入导出与备份；可选 dae 编译后端。

## API

HTTP API 见 [docs/API.md](docs/API.md)。
