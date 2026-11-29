# 方案：自建服务器 + 订阅生成 + 用量工作台 + 外部订阅（合并 Trojan 脚本）

状态：已实现（v0.10，待真机验收） · 日期：2026-11-29

v2 的变化：
- 改为在工作区里已有的 v0.9「我的服务器」代码上扩展，不再新建一套服务器表；
- 新增第 6 节「用量统计与用量工作台」；
- 新增第 7 节「外部订阅」：外部订阅的规则永远排在我们自己的规则之后。

## 0. 已确定的决策

| # | 问题 | 决定 |
|---|---|---|
| 1 | 服务端内核 | **sing-box**（与 Switchyard 本地、中转机共用同一个固定版本 1.14.6） |
| 2 | Trojan 独立脚本 | 改成与 Switchyard **完全相同的服务器目录结构**，装出来的机器可以被 Switchyard 直接接管 |
| 3 | 订阅地址 | 由 **Switchyard 本机**提供 |
| 4 | 默认协议 | **Trojan + TLS**（Clash / Shadowrocket / Quantumult X 都支持）。v0.9 里已有的其它协议照样能进订阅 |
| 5 | 规则优先级 | **我们的规则 > 外部订阅的规则**，任何情况下都不会反过来 |

## 1. 目标

1. 在 Switchyard 里填一台 VPS 的 SSH 信息，一键部署出可以给手机、电脑直连的 Trojan 服务器，证书自动申请、自动续期。（v0.9 已经能部署多协议出口，这里补上多用户、伪装站和订阅。）
2. 为每个使用者生成订阅：Clash（mihomo / Clash Verge Rev）、Shadowrocket、Quantumult X，另外提供 sing-box 和纯链接列表两种格式。
3. 规则只写一份通用规则，按客户端自动转换。转换不了的写法会明确提示，不会悄悄丢掉。
4. 以前用 Trojan 脚本装的服务器（trojan-gfw / Xray 的各种旧版本）能一键升级到新结构，或者直接被 Switchyard 接管，老客户端不用改。
5. **用量**：按订阅用户、服务器、时间统计流量，支持配额、到期和异常提醒，集中在一个「用量工作台」页面里查看。
6. **外部订阅**：导入机场等第三方订阅，节点定时自动更新，它的规则也能导入，但优先级始终低于我们自己的规则。

暂不做：按流量计费收款、多管理员、服务器之间组网、单个用户限速（sing-box 服务端不支持按用户限速）。

## 2. 总体结构

```mermaid
flowchart LR
  subgraph Home[本机 Switchyard]
    UI[管理面板 :8880] --> API
    API --> DB[(switchyard.db)]
    API --> Deploy[部署任务 SSH]
    API --> Render[订阅渲染 internal/subscribe]
    API --> Usage[用量汇总 internal/usage]
    Ext[外部订阅刷新 internal/extsub] --> DB
    Sub[订阅端口 :8881 只开放 /sub/] --> Render
  end
  Deploy -- SSH --> VPS
  Usage -- SSH 定时拉取 --> Agent
  subgraph VPS[VPS（标准结构）]
    SB[sing-box\ntrojan :443 + ACME 证书] -- 非 trojan 流量回落 --> NG[nginx 伪装站 :80]
    Agent[sy-agent 用量采集] -- 127.0.0.1 Clash API --> SB
  end
  Provider[机场 / 第三方订阅] -- HTTP 拉取 --> Ext
  Phone[手机 / 电脑客户端] -- 拉取订阅 --> Sub
  Phone -- trojan/TLS --> SB
  Phone -. 外部订阅的节点 .-> Provider
  Script[trojan_install.sh 独立脚本] -. 同样的结构 .-> VPS
```

## 3. 服务器标准结构（脚本和 Switchyard 共用）

沿用 v0.9 的部署结构（`internal/relay/scripts.go`、`scripts_server.go`、`serverconf.go`），只增加下面几项：

| 项目 | 值 |
|---|---|
| 程序 | `/opt/switchyard-relay/<版本>/sing-box`，`current` 软链接指向当前版本（已有） |
| 配置 | `/etc/switchyard-relay/config.json`（`root:sy-relay 0640`，写入前先 `sing-box check`，已有） |
| 数据 / 证书 | `/var/lib/switchyard-relay`（ACME 数据放在 `acme/` 下，已有） |
| 服务 | `switchyard-relay.service`，以 `sy-relay` 用户运行（已有） |
| **归属标记**（新增） | `/etc/switchyard-relay/owner`：Switchyard 写 `<实例ID>:<服务器ID>`，独立脚本写 `standalone` |
| **状态文件**（新增） | `/etc/switchyard-relay/state.env`：`LAYOUT_VERSION`、`MANAGED_BY`、`DOMAIN`、`CREATED_AT` |
| **伪装站**（新增，可选） | nginx 监听 `0.0.0.0:80`，网站目录 `/usr/share/nginx/html`；trojan 入站把非 trojan 流量回落到 `127.0.0.1:80` |
| **用量采集**（新增，可选） | `/opt/switchyard-relay/agent/sy-agent` + `switchyard-agent.service`，数据在 `/var/lib/switchyard-relay/usage/`（见第 6 节） |

**服务文件**：v0.9 已经允许绑定 443（ACME 入站要用）。新增的伪装站和回落不需要再改权限。

**trojan 入站**在 v0.9 的 `InboundSpec` 上扩展：

- 新增字段 `fallback`：`""` 或 `nginx`。只对 `trojan` + `tlsMode=acme` 有效，生成 `"fallback": {"server":"127.0.0.1","server_port":80}`；
- 默认端口 443；
- 目录里新增一项预设「Trojan · 自己的域名（推荐给手机）」：`trojan` + `tcp` + `acme` + `fallback=nginx`，端口 443。

**证书**（v0.9 已有，这里只补验证项）：
- 用顶层 `certificate_providers`，不用内联 `tls.acme`；
- 80 端口留给 nginx 时关闭 HTTP 验证，只用 443 上的 TLS-ALPN 验证；
- 80/443 都不能对外开放时，可以用 DNS 验证（`dns01_challenge`，填 Cloudflare / 阿里云的 token）；
- **M1 第一件事**：实测 TLS-ALPN 验证和带 `fallback` 的 trojan 入站能否同时工作。如果不行，退回方案是 HTTP 验证改走 `alternative_http_port`，由 nginx 把 `/.well-known/acme-challenge/` 反代过去。

**多用户**（核心改动）：v0.9 每个入站的 `users` 里只有一个 `u`，就是 Switchyard 自己用的那一个。
- 保留 `u`，它对应「本机」，也就是 Switchyard 生成的节点；
- 每个订阅用户在每个入站里加一项 `s<用户ID>`，凭据各不相同；
- 停用一个用户，只删除他那一项，然后重新下发配置；
- 服务端路由为每个用户加一条 `{"auth_user":["s12"],"action":"route","outbound":"direct"}`，用量采集靠它来区分用户（第 6 节）；
- 支持多用户的协议：vless vmess trojan shadowsocks(2022) hysteria2 hysteria tuic anytls shadowtls naive socks http mixed；
- **snell 不支持多用户**，所以 snell 入站不进订阅，界面上会提示。

## 4. M0：Trojan 独立脚本 v2（Trojan 仓库）

### 4.1 安装
`trojan_install.sh` 的菜单保持不变，安装结果改成第 3 节的标准结构：
- sing-box 固定 1.14.6，并用 sha256 校验，校验值与 `internal/relay/pins.go` 保持一致；
- 证书交给 sing-box 的 ACME，nginx 只负责伪装站；
- 输出 `trojan://` 链接和 `clash.yaml`。独立模式下没有 Switchyard，订阅文件暂时由 VPS 上的 nginx 提供，路径为 `/<随机目录>/clash.yaml`；
- 去掉 trojan-gfw 的 Windows / macOS 命令行客户端包（停更，并且捆绑的 OpenSSL 1.1 已停止安全更新），改为推荐 v2rayN / Clash Verge Rev / Shadowrocket；
- `cert_renew.sh` 和 Xray 相关菜单项下线，`cert_renew.sh` 只在升级流程里用来清理旧的定时任务。

### 4.2 识别旧安装

| 类型 | 判断依据 | 密码从哪读 | 证书 |
|---|---|---|---|
| A1 | `/usr/src/trojan/server.conf`，服务运行 `/usr/src/trojan/trojan` | `server.conf` 的 `password[]` | `/usr/src/trojan-cert/`，acme.sh standalone |
| A2 | 同 A1，acme.sh 域名记录里带 `Le_Webroot` | 同上 | 同上，webroot |
| A3 | `/usr/local/etc/trojan/config.json` + `/usr/local/bin/trojan` | `config.json` 的 `password[]` | 按配置里 `ssl.cert` 的路径 |
| A4 | `/usr/local/etc/xray/config.json`，服务名 `trojan`（上一轮改的 Xray 版） | `inbounds[].settings.clients[].password` | `/usr/src/trojan-cert/` + `cert_renew` 定时任务 |
| S | 存在 `state.env` 且 `owner=standalone` | 已经是新结构，只做版本升级 | sing-box ACME |
| M | `owner` 是 Switchyard 的格式 | 拒绝操作，提示"这台机器由 Switchyard 管理" | – |
| ? | 以上都不符合 | 列出发现的东西后退出，不做改动 | – |

识别逻辑写成独立的 `detect_legacy.sh`，**同一份脚本**会嵌进 Switchyard 的探测步骤里（第 5.4 节）。它的输出用 `key=value` 格式，和现在 `probeScript` 的输出格式一致。

### 4.3 升级流程（`bash trojan_install.sh upgrade [-y]`；运行时识别到旧版也会提示）
1. **预检**：确认是 root、有 systemd、架构是 amd64 / arm64、剩余空间不少于 200MB、时钟偏差不超过 30 秒、域名解析到本机。
2. **备份**：把旧配置、服务文件、`nginx.conf`、acme.sh 的域名记录、证书目录、客户端下载目录打包成 `/var/backups/trojan-upgrade-<时间>.tgz`。
3. **读取**：域名、全部密码、端口、伪装站目录、客户端下载用的随机目录。
4. **部署新结构**：安装 sing-box；生成配置，旧密码全部写入 `users`（`name` 为 `legacy-1`、`legacy-2`…）；先执行 `sing-box check`。
5. **证书**：
   - 旧证书剩余超过 7 天时，先把旧证书复制到 `/var/lib/switchyard-relay/legacy-cert/`，用文件方式加载，保证切换时证书不中断；
   - 新服务跑起来以后，再切换到 ACME 方式，并确认 ACME 已经签发成功；
   - 旧证书剩余 7 天或更少时，直接用 ACME。
6. **切换**：停止并禁用旧服务（`trojan`），启动 `switchyard-relay`。
7. **自检**：
   - 443 端口用的证书和域名一致；
   - 用浏览器方式访问能回落到伪装站；
   - 本机临时启动一个 sing-box 客户端，用**每个旧密码**各连一次。
8. **失败回滚**：还原备份、恢复旧服务、删除新服务，打印失败原因。
9. **清理**：
   - 删除 acme.sh 的 cron 和 `trojan-cert-renew` 定时器；
   - 旧程序保留 7 天，下次运行脚本时提示是否删除；
   - 写入 `state.env`，重新生成 `clash.yaml`，随机目录沿用原来的，老链接不失效。

## 5. Switchyard：服务器多用户 + 订阅（proxy-router）

### 5.1 数据模型（第 N+1 次数据库迁移；N 是 v0.9 的最后一次）

**`relays` 表**：v0.9 已经把它当「我的服务器」用了，只再加两列：

| 新字段 | 说明 |
|---|---|
| `traffic_quota_gb`、`traffic_reset_day` | VPS 套餐每月的流量额度和重置日，给用量工作台用（第 6 节） |
| `agent_enabled` | 是否部署用量采集程序，默认开 |

`InboundSpec` 加 `fallback`（第 3 节）。DNS 验证的 token 放进已有的加密 `ServerSecrets`，新增字段 `DNSToken`。

**新表**：

```
subscribers(id, name, note, token_sealed, token_hash UNIQUE, rule_profile_id, enabled,
            expires_at NULL, quota_bytes NULL, quota_reset_day NULL,   -- NULL = 不限 / 不重置
            paused_reason,                                             -- '' | quota | expired | manual
            include_external,                                          -- 是否把外部订阅的节点也给这个人
            created_at, updated_at, last_fetch_at, last_fetch_ua)
subscriber_secrets(subscriber_id PRIMARY KEY, secrets_sealed)          -- 每台服务器、每个入站的凭据
                                                                       -- AAD "switchyard-subscriber:<id>"
subscriber_servers(subscriber_id, relay_id)                            -- 能使用哪些服务器
rule_profiles(id, name, inherit_global, final_target, created_at, updated_at)
rule_profile_rules(id, profile_id, position, enabled, match_json, target, note)
```

- **规则**：直接用 v0.9 的 `model.Rule` / `RuleMatch`，包括 `logical`、`invert`、`ruleSet` 这些新写法。`target` 是订阅里的出口，取值为 `proxy`、`auto`、`direct`、`block`、`server:<id>` 或 `ext:<外部订阅ID>`。
- **`inherit_global`**：勾选后，这套方案的规则后面会接上本机的全局规则；全局规则里的出口按 5.5 节换算。
- **token**：`token_hash` 存 sha256，用来查找订阅；`token_sealed` 加密保存，方便界面反复显示订阅链接。
- **凭据**：放在单独的表里加密保存，结构和 `ServerSecrets.Inbounds` 一样，以 `relay_id/inbound_key` 为键。新加入站时自动生成，删除入站时一起删掉。
- **旧密码**：接管旧服务器时，旧密码导入为一个订阅用户「旧客户端（<服务器名>）」，凭据就是原来的密码。

### 5.2 生成服务器配置
- 扩展 v0.9 的 `relay.ServerConfig`：每个入站的 `users` 由 `u` 加上所有可以使用这台服务器、并且处于启用状态的订阅用户组成；
- 再加上每个用户一条 `auth_user` 路由规则，以及只监听 `127.0.0.1` 的 Clash API（给 `sy-agent` 读）；
- 增减或停用订阅用户、重置密码时，只重新下发配置并重启服务，不重新上传程序。用 v0.9 已有的 `PendingDeploy` 和 `SpecHash` 判断要不要下发；用户列表也算进哈希。

### 5.3 部署流程的变化（`relay/deploy_server.go`）

在 v0.9 的步骤里插入：
- **检查域名**：v0.9 已有 ACME 的检查，这里补一条：80/443 被别的程序占用时，说明是哪个进程；
- **伪装站**：`fallback=nginx` 时，用系统包管理器安装 nginx，写入只监听 80 的配置，放上伪装站页面；
- **用量采集**：上传 `sy-agent`，写入并启动 `switchyard-agent.service`；
- **连通性测试**：TCP 连通之后，本机用 `u` 的密码跑一次完整的 trojan 握手。

### 5.4 接管旧服务器
- **探测**：系统探测时附带运行 `detect_legacy.sh`。结果里新增 `legacy` 字段，取值 `A1`–`A4`、`S` 或空。
- **界面**：识别到旧安装时显示「接管这台服务器」，并列出将要做的事。
- **任务步骤**：连接 → 识别 → 备份 → 准备 sing-box → 上传 → 写入配置（旧密码转成「旧客户端」用户）→ 切换服务 → 等待证书 → 用每个旧密码做连接自检 → 清理。失败就回滚。
- **复用**：流程和 4.3 节相同。备份和回滚脚本放进 `scripts_server.go`，独立脚本里也用同一份。

### 5.5 订阅生成（新增 `internal/subscribe`）

**中间结构**：

```go
type Profile struct {
    Servers  []Server       // 名称、地址、端口、协议参数、该用户的凭据
    External []ExtSource    // 外部订阅：节点 + 已换算好出口的规则（第 7 节）
    Groups   []Group        // proxy(手动选择) / auto(自动测速) / 每个外部订阅一个组
    Rules    []LayeredRule  // 已按优先级合并好，见下
    Final    string         // 没匹配上时走哪个出口
}
type LayeredRule struct{ Layer string; Rule model.Rule }     // Layer: profile | global | external:<id>
type Warning struct{ Layer string; RuleIndex int; Target, Field, Message string }
```

**规则合并顺序**（从上往下，先匹配到的生效）：

1. 订阅用户所用规则方案里的规则（layer `profile`）；
2. 方案勾选了 `inherit_global` 时，接上本机全局规则（layer `global`）；
3. 外部订阅的规则，按外部订阅列表的顺序依次排列（layer `external:<id>`，第 7 节）；
4. 兜底出口：规则方案设置了 `final_target` 就用它；否则用第一个外部订阅的 `MATCH`；都没有就用 `proxy`。

第 1、2 层永远排在第 3 层前面，所以外部订阅的规则无论怎么写，都覆盖不了我们的规则。兜底永远放在最后，只决定「都没匹配上时去哪」。

**格式**：每种客户端一个生成函数 `Render(p Profile, target string) (body []byte, ctype string, warns []Warning)`。

| target | 输出 |
|---|---|
| `clash` | mihomo YAML：`proxies` + `proxy-groups` + `rule-providers` + `rules` |
| `shadowrocket` | `.conf`：`[General]` `[Proxy]` `[Proxy Group]` `[Rule]`，规则集用 `RULE-SET` 引用本机地址 |
| `quanx` | `[server_local]` `[policy]` `[filter_remote]` `[filter_local]` |
| `singbox` | sing-box 客户端 JSON |
| `links` | base64 编码的分享链接列表（复用 v0.9 的 `ShareLinks`，凭据换成该用户的） |

**规则转换**：
- 标「待实测」的项目，必须在 M2 用真实客户端逐项验证；
- 转换不了的生成 `Warning`，在预览里显示；
- v0.9 新增的条件，按最后几行处理。

| 通用规则字段 | clash | shadowrocket | quanx |
|---|---|---|---|
| `domain` | `DOMAIN` | `DOMAIN` | `HOST` |
| `domainSuffix` | `DOMAIN-SUFFIX` | `DOMAIN-SUFFIX` | `HOST-SUFFIX` |
| `domainKeyword` | `DOMAIN-KEYWORD` | `DOMAIN-KEYWORD` | `HOST-KEYWORD` |
| `domainRegex` | `DOMAIN-REGEX` | 待实测，不支持就丢弃 | 丢弃 |
| `geosite` | `RULE-SET`（本机生成的规则集） | `RULE-SET`（本机生成的规则集） | `filter_remote`（本机生成的规则集） |
| `ruleSet`（v0.9 用户规则集） | 同 geosite，由本机转换成各家格式 | 同左 | 同左 |
| `geoip` | `GEOIP` | `GEOIP` | `GEOIP` |
| `ipCidr` | `IP-CIDR` / `IP-CIDR6` | `IP-CIDR` / `IP-CIDR6` | `IP-CIDR` / `IP6-CIDR` |
| `ipIsPrivate` | `GEOIP,private` 或展开成私有网段 | 展开成私有网段 | 展开成私有网段 |
| `port` / `portRange` | `DST-PORT` | `DST-PORT`（待实测） | 丢弃 |
| `network` | `NETWORK` | 丢弃 | 丢弃 |
| `sourceIpCidr` / `sourcePort` | `SRC-IP-CIDR` / `SRC-PORT` | 丢弃 | 丢弃 |
| `protocol` / `client` / `ipVersion` | 丢弃 | 丢弃 | 丢弃 |
| `logical` and / or、`invert` | `AND` / `OR` / `NOT` | 待实测 | 丢弃整条，并给出提示 |
| 一条规则里有多个字段 | `AND,(…)` | `AND,(…)`（待实测） | 按域名部分拆成多条，并给出提示 |
| `final`（兜底出口） | `MATCH` | `FINAL` | `final` |

「丢弃」都会产生提示。只要一条规则的关键条件被丢掉，就丢弃**整条规则**，不会只丢一部分条件，否则规则会比原来匹配得更宽。

**出口映射**：
- `proxy` 对应名为「节点选择」的手动选择组；
- `auto` 对应「自动选择」（clash 用 `url-test`，quanx 用 `url-latency-benchmark`）；
- `server:<id>` 对应该服务器的节点名；
- `ext:<id>` 对应该外部订阅的组；
- `direct` / `block` 对应各客户端里的直连和拒绝写法；
- 全局规则里的 `node:<id>`：如果是自建服务器生成的节点，就换成 `server:<id>`；如果是外部订阅的节点，就换成 `ext:<订阅ID>`；其它节点没法放进别人的订阅，换成 `proxy` 并给出提示。

**规则集由本机生成**：
- 已经能按 `Settings.GeositeURL` 下载 `.srs`，v0.9 还有 `Settings.RuleSets`；
- 新增一个缓存模块：用 `sing-box rule-set decompile` 把 `.srs` 转成 JSON，再生成三种格式的规则文件（clash 的 classical 格式、Shadowrocket 和 Quantumult X 各自的列表格式）；
- 生成的文件放在 `data/subscribe/rulesets/`，每 24 小时刷新一次；
- 订阅里引用的规则集地址也指向本机：`<订阅地址>/sub/<token>/rules/<名称>.<格式>`。

### 5.6 订阅服务（本机）

- **单独的端口**：新增启动参数 `-sub-listen`，默认 `0.0.0.0:8881`，只注册 `/sub/` 路由。不走登录 cookie 和 CSRF 校验，不嵌入前端页面；即使把这个端口开到公网，也碰不到管理接口。
- **对外地址**：新增设置 `Settings.SubscriptionBaseURL`，比如 `https://sub.example.com` 或 `http://192.168.1.10:8881`，用来生成界面上的订阅链接和二维码。为空时用 `PublicHost` 加订阅端口。
- **路由**：
  - `GET /sub/{token}`：根据 User-Agent 判断客户端（`clash` / `mihomo` / `Clash Verge` 返回 clash，`Shadowrocket` 返回 shadowrocket，`Quantumult` 返回 quanx），判断不出来时返回 `links`；
  - `GET /sub/{token}/{target}`：显式指定格式；
  - `GET /sub/{token}/rules/{name}.{fmt}`：规则集文件。
- **响应头**：
  - `profile-update-interval: 12`；
  - `content-disposition`，带订阅名；
  - `subscription-userinfo: upload=…; download=…; total=…; expire=…`，数据来自第 6 节的用量统计和这个用户的配额、到期时间。客户端会把它显示成「已用 / 剩余流量、到期日」。
- **安全**：
  - token 是 32 字节随机数（base64url 编码），可以在界面上重置，重置后旧 token 立即失效；
  - 用 token 的 sha256 查找，比较时用常量时间比较；
  - 按 IP 限速，失败次数多了就暂停响应；
  - 日志里不记录 token；
  - 停用或过期的用户一律返回 404；
  - 因为超额被暂停的用户照常返回订阅，好让客户端看到「流量已用完」，但服务器上已经没有他的凭据，连不上。
- **可达性**：订阅在本机，手机在家里的局域网内一定能更新。在外网更新需要你自己有公网 IP 加端口映射、DDNS、反向代理或内网穿透（frp / Cloudflare Tunnel 等）。界面上会说明这一点，并提供「复制订阅链接 / 二维码 / 下载配置文件」，在外网也可以手动导入。
- **拉取记录**：每次拉取写一条 `sub_fetch_log`（表结构见 6.2 节），用量工作台里能看到谁、什么时候、从哪个 IP、用什么客户端拉过订阅。

## 6. 用量统计与用量工作台

### 6.1 统计什么

| 数据 | 来源 | 粒度 | 保留 |
|---|---|---|---|
| 每个订阅用户在每台服务器上的上行 / 下行字节、连接数、同时在线的不同来源 IP 数 | VPS 上的 `sy-agent` | 每小时 | 小时数据 35 天，之后汇总成每天，保留 400 天 |
| 每台服务器网卡的总流量 | `sy-agent` 读 `/proc/net/dev` | 每小时 | 同上 |
| 订阅拉取记录：时间、来源 IP、User-Agent、格式、结果 | 本机订阅服务 | 每次 | 90 天 |
| 外部订阅的套餐用量（已用、总量、到期） | 外部订阅响应里的 `subscription-userinfo` | 每次刷新 | 只保留最新值和 30 天的每日快照 |
| 本机设备经过各节点的流量（可选，M4） | 本机 sing-box 的 Clash API（`activity.go` 已经在轮询） | 每小时 | 同第一行 |

**隐私**：默认不记录访问了哪些网站。来源 IP 只用于计数和「疑似共享」提醒；明文 IP 只保留在订阅拉取记录里，到期删除。

### 6.2 服务器上怎么采集

sing-box 服务端没有直接可用的按用户流量统计：
- V2Ray API 能统计，但按官方文档它要编译时加 `with_v2ray_api`，官方发布包默认不带；我们固定使用官方包并校验 sha256，不想自己编译（M1 再确认一次）；
- Clash API 的连接列表里，每条连接有字节数和命中的路由规则。规则字符串里带 `auth_user=s12`，`activity.go` 已经在本机实测过这种写法能区分用户。

所以新增一个很小的采集程序 **`sy-agent`**（新目录 `cmd/sy-agent`，Go 写，静态编译 amd64 / arm64）：
- 和 Switchyard 一起发布：两个架构的版本都嵌进 Switchyard 程序里（压缩后各约 2–3MB），部署时随 sing-box 一起上传，不需要从外网下载；
- 以 `sy-relay` 用户运行，单独的 `switchyard-agent.service`，同样做了加固；
- 每 5 秒读一次 `127.0.0.1` 上的 Clash API（带 secret），按连接 ID 计算增量，再按用户累加到当前小时；
- 只写本地文件（`usage/<小时>.json`，每行一条），**不开放任何端口**；
- Switchyard 离线时照样记录，回来以后补拉，数据不会丢；
- **误差**：两次读取之间建立又关闭的短连接会漏记，统计值会**略少于**实际流量，界面上标注为「近似值」。M1 实测误差有多大。

**拉取**：
- Switchyard 每 15 分钟（可调）通过 SSH 执行 `sy-agent export --since <游标>`，拿到新的小时数据写进本机数据库；
- 按（用户、服务器、小时）覆盖写入，重复拉取不会重复计数；
- 用量工作台上有「立即刷新」按钮。

**新表**：

```
usage_hourly(subscriber_id, relay_id, hour, up, down, conns, peak_ips,   PRIMARY KEY(subscriber_id, relay_id, hour))
usage_daily(subscriber_id, relay_id, day, up, down, conns, peak_ips,     PRIMARY KEY(subscriber_id, relay_id, day))
server_traffic_hourly(relay_id, hour, rx, tx,                            PRIMARY KEY(relay_id, hour))
usage_cursor(relay_id PRIMARY KEY, cursor, last_ok_at, last_error)
sub_fetch_log(id, subscriber_id, at, ip, ua, target, status)
ext_sub_usage(ext_id, day, upload, download, total, expire,              PRIMARY KEY(ext_id, day))
alerts(id, kind, ref, level, message, created_at, resolved_at)          -- 提醒，见 6.4
```

`subscriber_id = 0` 表示 `u`，也就是本机自己的用量。

### 6.3 配额和到期
- 订阅用户可以设置「每月流量额度 + 重置日」和到期时间；
- 每次拉取用量后检查：用量超额或已经过期，就把 `paused_reason` 设为 `quota` 或 `expired`，从各服务器的 `users` 里去掉他，重新下发配置；
- 到了重置日，或者在界面上手动续期、加额度，会自动恢复；
- **延迟**：超额后最多再用一个拉取周期（默认 15 分钟）才会被停用，而且只有 Switchyard 在线时才会停用。在界面上写明这一点；
- 服务器的 `traffic_quota_gb` 只做提醒，不会自动停机。

### 6.4 提醒

| 提醒 | 条件 |
|---|---|
| 用户流量快用完 | 本周期用量 ≥ 80%，以及已用完 |
| 用户快到期 | 7 天内到期，以及已到期 |
| 疑似共享订阅 | 同一小时内同时在线的不同来源 IP 数 ≥ N（默认 4），或者 24 小时内拉取订阅的不同 IP ≥ M（默认 6） |
| 服务器流量快用完 | 按本月到目前为止的用量线性推算，月底前会超出套餐，或者已用 ≥ 90% |
| 采集中断 | 某台服务器超过 1 小时没有新数据，或者 SSH 拉取失败 |
| 证书快过期 | ACME 证书剩余不到 14 天（说明自动续期出了问题） |
| 外部订阅异常 | 刷新失败、套餐流量剩余不到 10%、或 7 天内到期 |

提醒在用量工作台顶部和概览页显示，可以标记为已处理。暂不做邮件、Telegram 通知。

### 6.5 用量工作台（新页面 `/usage`）

- **顶部数字**：今日流量、本月流量、活跃用户数（24 小时内有流量）、当前在线连接数、未处理的提醒数。
- **趋势图**：
  - 按小时或按天显示，范围可选 24 小时 / 7 天 / 30 天 / 本计费周期；
  - 可以切换按用户或按服务器堆叠；
  - 点图例可以只看某一项。
- **订阅用户表**：
  - 每行显示本周期用量和配额进度条、到期时间、最后在线时间、峰值在线 IP 数、最后拉取订阅用的客户端；
  - 可以排序；
  - 行内可以直接停用、续期、加额度；
  - 点进去是这个用户的详情：每台服务器每天的用量、订阅拉取记录。
- **服务器表**：本月流量和套餐进度、推算月底用量、采集状态、证书到期时间。
- **外部订阅卡片**：每个外部订阅的已用 / 总量 / 到期，以及最近一次刷新的结果。
- **导出**：当前视图导出成 CSV。

**图表**：前端目前没有图表库。建议引入 uPlot（约 50KB，适合时间序列），或者自己手写 SVG 柱状图。

### 6.6 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/usage/summary?range=` | 顶部数字和趋势图数据 |
| GET | `/api/usage/subscribers?range=` | 用户表 |
| GET | `/api/usage/subscribers/{id}?range=` | 单个用户的详情 |
| GET | `/api/usage/servers?range=` | 服务器表 |
| GET | `/api/usage/fetch-log?subscriber=&limit=` | 订阅拉取记录 |
| POST | `/api/usage/refresh` | 立即拉取一次所有服务器 |
| GET | `/api/usage/export.csv?…` | 导出 CSV |
| GET/POST | `/api/alerts`、`/api/alerts/{id}/resolve` | 提醒列表、标记为已处理 |

## 7. 外部订阅

### 7.1 现状和要改的地方
- **现状**：现在只能在「节点」页粘贴订阅地址做**一次性**导入（`easy.go` 里的 `fetchSubscription` 和 `linkparse`）。导入以后就是普通节点，`Source` 字段只是一个文字标签，不会自动更新。另外，`subscription-userinfo` 已经能解析，但没有保存下来。
- **要改**：把订阅变成一条长期保存的记录，它定时刷新，并且「拥有」它生成的节点和规则。

### 7.2 数据模型

```
external_subs(id, name, url_sealed, ua, interval_min, enabled, position,   -- position 决定多个外部订阅之间的先后
              import_rules,                                                 -- 是否导入它的规则
              last_fetch_at, last_ok_at, last_error, last_userinfo_json,
              created_at, updated_at)
ext_sub_groups(ext_id, name, target)        -- 对方的策略组 → 我们的出口（见 7.4）
ext_sub_rules(id, ext_id, position, raw, rule_json NULL, target, warning)  -- 原文 + 换算结果
ext_sub_rulesets(ext_id, name, url, behavior, format, local_path, fetched_at)  -- 对方的 rule-providers
```

`nodes` 表加两列：`ext_sub_id`、`ext_key`，`ext_key` 是节点在这个订阅里的身份。这类节点和 v0.9 服务器生成的节点一样，只能改名称、启用状态和节点规则，其余字段由订阅决定。

### 7.3 刷新
- **刷新时机**：默认每 12 小时一次；对方返回 `profile-update-interval` 时用对方的值，但不短于 1 小时。也可以手动刷新。
- **拉取方式**：复用 `fetchSubscription`（直连、限制重定向、User-Agent 可设）。可选「通过某个节点拉取」，用于本机直连拉不到的订阅地址（M3 再做）。
- **支持的格式**：
  - Clash / mihomo YAML：节点 + 规则 + 策略组 + rule-providers；
  - sing-box JSON：节点 + `route.rules`，规则几乎可以一一对应；
  - base64 / 纯文本链接列表：只有节点。
  - Surge / Shadowrocket 的 conf 暂不支持导入，给出提示。
- **节点对比**：
  - `ext_key` = 协议 + 地址 + 端口 + 凭据的哈希；地址或凭据变了就当作新节点；
  - 只有名字变了，就更新名字。用户自己改过名字的，保留用户的名字；
  - **订阅里消失的节点**：如果有设备的默认出口或者规则指向它，就停用并标记「已从订阅移除」，界面上列出是谁在用，不直接删除，避免配置检查失败；否则直接删除。
- **结果**：每次刷新的结果（新增 / 更新 / 移除 / 失败原因）都记下来，在用量工作台和外部订阅页上显示。刷新失败时保留上一次的节点和规则不动。

### 7.4 规则导入和优先级

**换算**：把对方的规则逐条换算成 `model.Rule`。

| 对方规则 | 换算结果 |
|---|---|
| `DOMAIN` / `DOMAIN-SUFFIX` / `DOMAIN-KEYWORD` / `DOMAIN-REGEX` | 对应的 `domain*` 字段 |
| `GEOSITE` / `GEOIP` / `IP-CIDR(6)` / `SRC-IP-CIDR` / `DST-PORT` / `SRC-PORT` / `NETWORK` | 对应字段 |
| `AND` / `OR` / `NOT` | `logical` / `invert`（v0.9 已支持） |
| `RULE-SET,<名称>` | 下载对方的 rule-provider，转换成我们的规则集（见下面） |
| `MATCH` / `FINAL` | 这个订阅的兜底出口 |
| `PROCESS-NAME`、`SCRIPT`、`SUB-RULE`、`IN-PORT`、`UID` 等 | 跳过并给出提示 |

**出口**：对方规则指向的是对方的策略组，比如「🎥 奈飞」「DIRECT」「REJECT」，所以每个外部订阅有一张「对方策略组 → 我们的出口」对照表（`ext_sub_groups`）。
- **默认值**：
  - 对方的 `DIRECT` 对应 `direct`，`REJECT` 对应 `block`；
  - 成员全是 `DIRECT` 的组对应 `direct`；
  - 其它组都对应 `ext:<这个订阅>`，也就是「这个订阅的节点选择组」。
- **可以手动改**：比如把对方的「🎥 奈飞」改成指向我们的某台服务器。

**对方的 rule-providers**：
- 下载到 `data/extsub/<id>/`；
- classical / domain / ipcidr 这三种文本或 YAML 格式，转换成 sing-box 规则集给本机用，同时转换成 Shadowrocket / Quantumult X 的格式给订阅用；
- 生成 clash 订阅时，直接沿用对方原来的地址；
- `mrs` 二进制格式暂时转换不了：引用它的规则全部跳过，并给出提示。

**优先级（核心约束）**：

| 位置 | 顺序（先匹配到的生效） |
|---|---|
| 给订阅用户生成的订阅（5.5 节） | 规则方案 → 全局规则（勾选时）→ 外部订阅 1 的规则 → 外部订阅 2 的规则 … → 兜底 |
| 本机设备（`model.EffectiveRules`） | 设备规则 → 节点规则 → 全局规则 → **外部订阅规则（新增的 `external` 层）** → 设备默认出口 |

- 本机设备新增的 `external` 层，只在**设备的默认出口是这个外部订阅的节点**时生效，和现在的节点规则层一个道理；设备上可以关掉它（新字段 `InheritExternalRules`，默认开）。
- 在本机，外部规则的出口 `ext:<id>` 换算成「设备当前的默认出口节点」，因为本机没有对方的选择组。
- 外部订阅的规则在界面上**只读**，只能整体开关或调整对照表。想改某一条，就在我们自己的规则里写一条更具体的，它天然排在前面。
- `explain`（为什么走这里）和规则测试器要能显示「命中了外部订阅 X 的第 n 条」，`EffectiveRule.Source` 加上外部订阅的 ID 和名称。

### 7.5 和订阅用户的关系
- 订阅用户的 `include_external` 默认**关闭**：机场节点通常不允许转给别人用，要用户自己确认后再打开；
- 打开以后，这个用户的订阅里会加上外部订阅的节点（每个外部订阅一个组）和它的规则（排在我们的规则之后）；
- 外部节点的流量不经过我们的服务器，所以**不计入第 6 节的用量统计**。工作台上只显示对方返回的套餐用量。

### 7.6 接口和界面

| 方法 | 路径 | 说明 |
|---|---|---|
| GET/POST/PUT/DELETE | `/api/external-subs…` | 外部订阅的增删改查；返回内容不带订阅地址里的 token，只显示打码后的地址 |
| POST | `/api/external-subs/{id}/refresh` | 立即刷新 |
| GET | `/api/external-subs/{id}/rules` | 换算后的规则和提示 |
| PUT | `/api/external-subs/{id}/groups` | 修改策略组对照表 |
| PUT | `/api/external-subs/order` | 调整多个外部订阅之间的先后 |

**界面**：
- 「节点」页里的「从订阅导入」改成「添加外部订阅」，原来的一次性导入保留为「只导入一次」；
- 新的「外部订阅」页：
  - 订阅卡片显示套餐用量、上次刷新时间和结果、节点数、规则数和提示数；
  - 详情页有三个标签：节点、规则（只读，原文和换算结果并排显示）、策略组对照表；
- 规则相关的页面（全局规则、设备规则、规则方案）底部用灰色显示「之后还有外部订阅规则 n 条」，可以展开查看，让优先级一目了然。

## 8. 接口汇总（服务器与订阅部分）

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/servers/{id}/adopt` | 接管旧服务器（任务，进度查询方式和部署一样） |
| GET/POST/PUT/DELETE | `/api/subscribers…` | 订阅用户 |
| POST | `/api/subscribers/{id}/token` | 重置 token |
| POST | `/api/subscribers/{id}/password` | 重置该用户在各服务器上的凭据，并重新下发配置 |
| POST | `/api/subscribers/{id}/renew` | 续期或加额度，并解除暂停 |
| GET | `/api/subscribers/{id}/preview?target=` | 预览订阅内容和转换提示 |
| GET/POST/PUT/DELETE | `/api/rule-profiles…` | 规则方案 |

用量接口见 6.6 节，外部订阅接口见 7.6 节。

**界面**：
- **服务器页**（v0.9 的 `ServersView`）：
  - 入站卡片加上「伪装站」开关；
  - 服务器卡片加上本月流量和采集状态；
  - 新建向导的探测步骤里显示「识别到旧安装」。
- **订阅页**：
  - 订阅用户列表（启用状态、本周期用量、上次拉取时间和客户端）；
  - 详情里能复制订阅链接、看二维码；
  - 预览分 Clash / Shadowrocket / Quantumult X 三个标签，用现有的 Monaco 编辑器只读显示，转换提示列在旁边。
- **规则方案页**：
  - 复用 v0.9 的 `RuleBuilder`、`RuleSetsPanel`；
  - 出口选择换成订阅里的出口：节点选择 / 自动选择 / 直连 / 拒绝 / 某台服务器 / 某个外部订阅。

## 9. 分期与验收

| 阶段 | 内容 | 验收标准 |
|---|---|---|
| M0 | 独立脚本 v2：标准结构安装 + 识别旧安装 + 一键升级 / 回滚 | 在 Debian 12 / Ubuntu 24.04 / Rocky 9 的干净系统上安装通过；A1–A4 各造一台旧机器，升级后老客户端不改配置也能连，失败时能回滚 |
| M1 | 多用户入站 + 伪装站回落 + 订阅用户 + `clash` / `links` 订阅 + 订阅端口 + `sy-agent` 采集 | 从面板部署一台全新 VPS，Clash Verge Rev 扫码导入后能用；停用一个用户后只有他连不上；跑 1GB 下载，统计误差在可接受范围内（M1 定具体标准） |
| M2 | 规则方案 + 规则转换 + shadowrocket / quanx + 规则集 + 预览 | 用同一份规则，在三个客户端里抽查结果一致；所有「待实测」项都有结论并补上测试 |
| M3 | 外部订阅：定时刷新、节点对比、规则换算、策略组对照表、本机 `external` 层、订阅里的外部层 | 导入一个真实的 Clash 订阅，规则命中情况和在 mihomo 里直接用这个订阅一致；我们写一条冲突的规则，确认我们的规则生效；订阅删掉一个正在使用的节点时，节点被停用而不是被删除 |
| M4 | 用量工作台、配额 / 到期自动暂停、提醒、外部订阅套餐用量、`subscription-userinfo` | 配额用完后在一个拉取周期内被停用，客户端里能看到已用流量；Switchyard 关机 1 天后再开机，用量能补齐 |
| M5 | 接管旧服务器（复用 M0 的识别和回滚）、本机设备用量、通过节点拉取外部订阅 | 接管 A1–A4 和 M0 装的机器都成功，老密码变成「旧客户端」用户 |

M3 外部订阅和 M1、M2 的服务器侧工作关系不大，可以并行做。

**测试**：
- `internal/subscribe` 用 golden 文件测试，每种客户端的输出都和固定的期望文件比对；规则合并顺序单独测试，重点测「外部规则永远在后」；
- 外部订阅的换算用真实订阅脱敏后的样本做 golden 测试；
- `sy-agent` 用假的 Clash API 服务做测试：连接出现、增长、消失，跨小时，重启后继续；
- 部署和接管沿用 `relay_test.go` 里模拟服务器执行命令的写法；
- M0 脚本在 Docker 里分别造出 A1–A4 的旧环境，做端到端测试。

## 10. 风险与待验证

1. sing-box 的 TLS-ALPN 证书验证和带 `fallback` 的 trojan 入站能否同时工作（M1 第一件事；退回方案见第 3 节）。
2. 服务端 Clash API 的规则字符串里能否稳定带出 `auth_user`（本机已经验证过，服务端入站要再测一次）；`with_v2ray_api` 是否真的不在官方发布包里。
3. 用量采集的误差：短连接多的使用场景（网页浏览）下，漏记会有多少。
4. Shadowrocket 是否支持 `DOMAIN-REGEX`、`AND`、`DST-PORT`；Quantumult X 的 `filter_remote` 能否直接读取本机生成的规则集格式。
5. `sing-box rule-set decompile` 输出的 JSON 是否稳定：如果某个 geosite 分类里含正则，在 Quantumult X 里只能丢弃，需要提示。
6. 机场订阅格式五花八门（mihomo 扩展字段、`mrs` 规则集、`SUB-RULE`），换算覆盖不全的地方要有清楚的提示；有的机场会按 User-Agent 返回不同内容，默认 UA 用 `clash.meta`（已有设置）。
7. 订阅在本机时，手机在外网更新不了；需要在文档和界面上讲清楚，并提供「下载配置文件」的离线方式。
8. 配额停用依赖 Switchyard 在线；Switchyard 长时间离线时超额用户不会被停用。
9. 独立脚本里的 sing-box 版本和 sha256 要与 `pins.go` 保持同步：在 proxy-router 的 `pins_test.go` 里加一项检查，或者把校验值放到私仓的一个文件里，两边都从那里读。
10. 这份方案基于工作区里**尚未提交**的 v0.9 代码。v0.9 的数据结构如果在提交前还有变动，5.1 节要跟着调整。

## 11. 还需要你决定的小事

1. 独立脚本是否去掉 trojan-gfw 命令行客户端包（本方案默认去掉）。
2. 订阅端口默认值用 `8881` 是否合适，以及默认监听 `0.0.0.0` 还是只监听局域网地址。
3. 订阅用户「能使用哪些服务器」默认是全部服务器，还是要手动勾选（本方案默认全部）。
4. 是否同意在 VPS 上多跑一个 `sy-agent`。不同意的话，只能在 Switchyard 在线时通过 SSH 轮询，离线期间的用量会丢失。
5. 订阅用户的 `include_external`（把机场节点给别人用）默认关闭，是否同意。
6. 图表用 uPlot 还是手写 SVG（本方案倾向 uPlot）。
