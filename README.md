# Switchyard

Switchyard 是一个自托管的**按设备分流的代理路由器**。

- 你维护一组**节点**（上游代理：VLESS / VMess / Trojan / Shadowsocks / Hysteria2 / TUIC / SOCKS / HTTP / AnyTLS，可粘贴分享链接、订阅内容、Clash YAML 或 sing-box JSON 导入）；
- 每台**设备**（虚拟机、笔记本、容器、CI runner…）有自己的 SOCKS5 / HTTP 用户名和密码、一份**有序规则列表**和一个**默认出口**；
- 控制面（Go）把所有节点和设备编译成**一份** sing-box 配置，作为子进程运行 sing-box；每次修改都会先 `sing-box check`，失败不影响正在运行的配置，并保留最近 50 个配置版本。新增 / 修改 / 导入节点、设备和设置时，会先用 sing-box 校验候选配置，不通过直接返回 400（导入时只丢弃被拒绝的节点并在 `errors` 中列出），不会把坏数据写进数据库；手填节点不允许 `detour` / `domain_resolver` 字段（标签由系统生成）。
- 网页上的**实时网速**（设备、整个旁路由、每个节点）由后台主动推送（WebSocket，连不上时自动改为定时刷新）；本机和每台服务器都能看本期流量，并按「入站+出站 / 仅出站 / 仅入站」设置**流量额度提醒**（v0.16）。

所有设备共用一个 sing-box `mixed` 入站（同一端口同时支持 SOCKS5 和 HTTP 代理），按用户名区分设备。

## 安装

### 一键安装（Linux + systemd，amd64 / arm64）

一键安装：

```bash
curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash
```

装完终端里会显示一个设置链接，用浏览器打开，自己设置用户名和密码就能用。

```
================================================================
  Switchyard 已启动，还差最后一步
  用浏览器打开下面的链接，创建你的管理员账号和密码：

    http://192.168.1.10:8880/setup?token=XXXXXXXX

  （24 小时内有效，只能用一次；电脑和服务器要在同一个局域网）
  链接丢了？在服务器上运行：sudo switchyard setup-link
  Docker：docker compose exec switchyard switchyard setup-link
================================================================
```

- 忘记密码：`sudo switchyard admin-password`（Docker：`docker compose exec switchyard switchyard admin-password`），按提示输入两次新密码即可（服务运行中也能改）。
- 无人值守安装：`--username` / `--password`（或 `--password-file`），或环境变量 `SWITCHYARD_ADMIN_USERNAME` / `SWITCHYARD_ADMIN_PASSWORD`（Docker、直接运行二进制时）。例如 `curl … | sudo bash -s -- --username home --password -`（在终端里输入两次，不回显、不进进程列表）。

脚本会：从 [Releases](https://git.lingyu.org.cn/yanyu/proxy-router/releases) 下载对应架构的安装包并校验 sha256 → 安装 `switchyard` 和 `sing-box` 到 `/opt/switchyard`（并链接到 `/usr/local/bin/switchyard`，所以 `sudo switchyard …` 能直接用）→ 创建系统用户 `switchyard`（不可登录）和数据目录 `/var/lib/switchyard`（0700）→ 注册并启动 systemd 服务 `switchyard` → 打印面板地址和首次设置链接（开了 ufw / firewalld 时还会打印放行命令）。

| 选项 | 环境变量 | 默认值 | 说明 |
|---|---|---|---|
| `--version vX.Y.Z` | `SWITCHYARD_VERSION` | 最新正式版 | 安装指定版本 |
| `--port N` | `SWITCHYARD_PORT` | `8880` | 管理面板端口 |
| `--listen ADDR` | `SWITCHYARD_LISTEN` | `0.0.0.0` | 管理面板监听地址（只在内网用可填内网 IP 或 `127.0.0.1`） |
| `--sub-port N` | `SWITCHYARD_SUB_PORT` | `8881` | 订阅端口（只提供 `/sub/` 订阅链接，碰不到管理接口）；`0` = 关闭 |
| `--dir DIR` | `SWITCHYARD_DIR` | `/opt/switchyard` | 程序目录 |
| `--data DIR` | `SWITCHYARD_DATA` | `/var/lib/switchyard` | 数据目录 |
| `--password PW` | `SWITCHYARD_PASSWORD` | 不设置（用设置链接在浏览器里设置） | 无人值守安装：直接设置管理员密码（至少 8 位）；已有数据时只有显式指定才会重置。`--password -` 在终端里输入（不回显）。注意直接写在命令行上的密码在 `ps` 里可见 |
| `--password-file FILE` | `SWITCHYARD_PASSWORD_FILE` | – | 从文件第一行读取管理员密码，适合自动化 |
| `--username NAME` | `SWITCHYARD_USERNAME` | `admin` | 和 `--password` 一起用：管理员用户名（3–32 位字母、数字、`-`、`_`）；单独使用会被忽略 |
| `--base-url URL` | `SWITCHYARD_BASE_URL` | `https://git.lingyu.org.cn/yanyu/proxy-router/releases/download` | 安装包下载前缀（镜像 / 内网测试），实际下载 `<URL>/<版本>/<文件>` |
| `--github-mirror URL` | `SWITCHYARD_GITHUB_MIRROR` | 空 | 安装包里缺 sing-box 时从 GitHub 兜底下载所用的前缀，如 `https://ghfast.top/` |
| `--no-service` | `SWITCHYARD_NO_SERVICE=1` | 关 | 不装 systemd 服务（容器、无 systemd 的系统），结束时打印手动启动命令；会记住，升级时沿用 |
| `--service` | `SWITCHYARD_NO_SERVICE=0` | – | 改回安装 systemd 服务（覆盖上次的 `--no-service`） |
| `--force-data` | `SWITCHYARD_FORCE_DATA=1` | 关 | 数据目录非空但没有 `switchyard.db` 时仍然使用（会把整个目录改为 `switchyard` 所有、0700） |
| `--upgrade` | – | – | 升级，见下节 |
| `--uninstall [--purge]` | – | – | 卸载，见下节 |
| `-y` | `SWITCHYARD_YES=1` | 关 | 不询问直接执行 |

- **环境变量与 sudo**：sudo 默认会清掉调用者的环境变量，`SWITCHYARD_PORT=9000 curl … | sudo bash` 里的变量到不了脚本。要么写在 sudo 后面：`curl … | sudo SWITCHYARD_PORT=9000 bash`，要么 `curl … | sudo -E bash`。sudo 和 bash 的参数（包括 `sudo VAR=…`）都能在 `ps` 里看到，所以密码请用 `--password -` 或 `--password-file`。
- **目录保护**：`--dir` / `--data` 不能是系统目录（`/`、`/etc`、`/usr`、`/var`、`/var/lib`、`/opt`、`/srv`、`/home`、`/tmp` 等）或指向它们的软链接；数据目录必须不存在、为空或已经是 Switchyard 数据目录（含 `switchyard.db`），否则安装前就会停下，不改任何属主（确认无误可加 `--force-data`）。
- 安装包内缺 sing-box 时从 GitHub 兜底下载，下载后按脚本内置的官方 sha256 校验（换 `SING_BOX_VERSION` 时需同时设置 `SING_BOX_SHA256`）。
- **代理端口**（默认 `1080`）不由安装脚本管理，在面板“设置”中修改；面板端口别和它撞。
- 防火墙：只有 ufw 或 firewalld 确实开着时才打印对应的放行命令（只打印不执行），例如 `ufw allow 8880/tcp && ufw allow 1080`。
- systemd 服务以 `switchyard` 用户运行，只授予 `CAP_NET_BIND_SERVICE CAP_NET_ADMIN CAP_NET_RAW`（可绑定 1024 以下端口，并为将来的透明网关预留），并开启 `NoNewPrivileges`、`ProtectSystem=strict`（只有数据目录可写）、`ProtectHome`、`PrivateTmp` 等加固。
- 查看状态 / 日志：`systemctl status switchyard`、`journalctl -u switchyard -f`。
- 忘记管理员密码：`sudo switchyard admin-password`，输入两次新密码即可（服务运行中也能改；加 `-username NAME` 同时改用户名）。数据目录不是默认的 `/var/lib/switchyard` 时加 `-data DIR`。
- 设置链接丢了 / 过期了：`sudo switchyard setup-link`（`-new` 作废旧链接、生成新的）。已经设置过账号时它会提示改用 `admin-password`。

### Docker 镜像

每个正式版本都会推送多架构镜像（amd64 / arm64）`git.lingyu.org.cn/yanyu/proxy-router:<版本>`（以及 `<主.次>`、`latest`）。把 `docker-compose.yml` 里的 `image:` 换成它并删掉 `build:` 即可直接使用。容器入口会修正 `/data` 的属主后降权到 uid 10001 运行；要在宿主机网络上绑定 1024 以下端口，设 `SWITCHYARD_RUN_AS_ROOT=1`。

## 备份与迁移（v0.15）

把 Switchyard 整体搬到另一台机器，或者留一份配置备份。

- **导出**：「系统设置 → 备份与迁移 → 导出备份」，输入当前管理员密码，再设一个至少 8 位的备份密码，下载得到一个 `.sybak` 文件。文件里是全部数据（服务器、节点、设备、规则、订阅用户、外部订阅、设置），也包括服务器的 SSH 凭据和节点密钥，所以用备份密码加密。忘了备份密码就无法恢复，文件和密码都请保管好。
- **在新机器上恢复**：装好 Switchyard 后打开首次设置链接，点「从备份恢复」，选文件、输入备份密码，先「检查备份」看来源和内容，再恢复；恢复后用备份里的管理员账号登录。已经设置好的机器在「系统设置 → 备份与迁移 → 从备份恢复」里操作，还需要输入本机当前的管理员密码。一键安装（systemd）和 Docker 会自动重启完成恢复；手动运行的请自己重启，重启前可以在同一页「取消恢复」。
- **会保留什么**：默认保留本机的网络设置（监听地址、对外地址、订阅地址、可信代理、旁路由网卡和网段、自动升级）和本机的登录账号，两项都可以关掉。本机流量（网卡的流量记录和本机额度设置）始终保留本机的，不会换成备份里另一台机器的数字。其余全部换成备份里的。
- **旧数据**：恢复前的数据会移到 `<数据目录>/before-restore-<时间>/`，保留最近 3 份；确认新数据没问题后可以删除，例如 `sudo rm -rf /var/lib/switchyard/before-restore-*`。恢复后的数据打不开时会自动回到原来的数据，并在页面上提示原因；就算恢复过程中断电，原来的数据也不会丢。
- **不要两台同时管理同一批「我的服务器」**：恢复后如果原来那台还在运行，只让一台去部署这些服务器，否则配置会互相覆盖。导出备份时还没送到服务器的订阅用户改动，恢复后不会自动重试；有「立即部署」提示的服务器，确认由这台管理后再点。
- **命令行**（服务运行中也可以用）：

  ```bash
  sudo switchyard backup -data /var/lib/switchyard -out /root/switchyard.sybak
  sudo switchyard restore -data /var/lib/switchyard [-keep-local=false] [-keep-account=false] /root/switchyard.sybak
  sudo systemctl restart switchyard     # Docker：docker restart <容器名>
  ```

  备份密码从环境变量 `SWITCHYARD_BACKUP_PASSWORD` 读取，没有就在终端里输入（`backup` 要输两次）。`restore` 只是准备好，下次启动 Switchyard 时才生效；重启前删除 `<数据目录>/restore-staging` 即可取消。Docker：`docker exec -it <容器名> switchyard backup -data /data -out /data/x.sybak`。
- **版本**：新版本导出的备份不能恢复到旧版本上，先把这台升级到同版本或更新。

## 升级与卸载

```bash
# 升级到最新版（保留数据和账号，沿用现有端口、目录）
curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --upgrade
# 升级 / 回退到指定版本
curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --upgrade --version v0.3.0

# 卸载（保留 /var/lib/switchyard 里的数据，重装后自动沿用）
sudo bash /opt/switchyard/install.sh --uninstall
# 卸载并删除数据和 switchyard 用户（会要求确认，-y 跳过）
sudo bash /opt/switchyard/install.sh --uninstall --purge
```

**在面板里升级**：系统设置 → 运行状态 → 「检查版本」。用一键安装脚本（systemd）装的服务器可以直接点「立即升级」。面板会下载新版本、校验 sha256、重启服务，完成后需要重新登录。如果新版本没能启动，会自动回滚到原来的版本和升级前的数据库（命令行 `--upgrade` 也一样，旧程序保留为 `/opt/switchyard/*.prev`）。

打开「自动升级」后，每天凌晨 3–5 点检查到新版本就自动升级，只在一键安装（systemd）的服务器上生效。

用旧版本安装脚本装的服务器，先在服务器上运行一次上面的 `--upgrade` 命令，以后就能在面板里一键升级。Docker 部署请在 `docker-compose.yml` 所在目录运行 `docker compose pull && docker compose up -d`。

面板升级由 root 运行的 `switchyard-upgrade.path` / `switchyard-upgrade.service` 完成（服务本身没有权限替换自己）。日志在 `/var/lib/switchyard/upgrade/upgrade.log`，也可以用 `journalctl -u switchyard-upgrade` 查看。卸载时这两个服务会一起删除。

升级时（面板一键升级或命令行 `--upgrade`），下载并校验完新版本的安装包后，会交给**新安装包里的安装脚本**继续完成安装，所以服务单元、辅助脚本等总是按新版本的写法生成，不会出现“程序升级了、服务配置还是旧的”。安装包里的脚本不支持这种交接时（比较老的版本），照旧用当前脚本完成。

- 安装脚本会把非敏感的安装参数（目录、端口、监听地址、是否 `--no-service`）记在 `/etc/switchyard/install.conf`，升级、重装和卸载时自动读取；普通卸载保留它（和数据一起），`--purge` 才删除。密码从不写入任何文件或命令行。
- `--purge` 只删除确实是 Switchyard 数据目录（含 `switchyard.db`）或为空的数据目录；否则列出目录内容并拒绝删除。
- 重复执行安装命令是安全的：已有数据时不会改账号密码（除非显式 `--password`），服务单元没变化就不重写；还没设置账号时会再打印一次设置链接（升级也一样）。
- Docker Compose 部署的升级：`git pull && docker compose up -d --build`（或换成新版本镜像标签后 `docker compose pull && docker compose up -d`）。

## 快速开始

### Docker Compose（推荐）

```bash
git clone <repo> switchyard && cd switchyard
docker compose up -d --build
docker compose logs switchyard | grep setup     # 拿到首次设置链接，用浏览器打开
```

- 首次设置：打开日志里的 `http://<服务器IP>:8880/setup?token=…`，自己设置用户名和密码。链接丢了：`docker compose exec switchyard switchyard setup-link`。
- 忘记密码：`docker compose exec switchyard switchyard admin-password`。
- 无人值守：启动前 `export SWITCHYARD_ADMIN_USERNAME=home SWITCHYARD_ADMIN_PASSWORD='…'`（仅首次启动、还没有账号时生效）。
- 管理界面：`http://<服务器IP>:8880`
- 代理端口：`1080`（在“设置”中可改）
- 数据目录：`./data`（`switchyard.db` 和 `sing-box/` 工作目录）

compose 使用 `network_mode: host`，代理端口和管理端口直接监听在宿主机上。

### 从源码构建

需要 Go 1.26+、Node 22 + pnpm，以及 sing-box 1.12+（推荐 1.14.6）。

```bash
make web      # 构建前端并拷贝到 internal/webui/dist
make build    # 生成 bin/switchyard（前端已嵌入）
./bin/switchyard -data ./data     # 终端里打印首次设置链接；本机浏览器直接打开 http://127.0.0.1:8880 也行
```

命令行参数：

| 参数 | 默认值 | 说明 |
|---|---|---|
| `-listen` | `0.0.0.0:8880` | 管理界面 / API 监听地址 |
| `-sub-listen` | `0.0.0.0:8881` | 订阅端口，只注册 `/sub/` 路由；`-sub-listen=` 关闭 |
| `-data` | `./data` | 数据目录 |
| `-sing-box` | 在 `PATH` 中查找 | sing-box 可执行文件路径 |
| `-clash-api` | `127.0.0.1:9090` | sing-box Clash API 地址（仅回环，用于测速） |
| `-v` | 关 | 调试日志 |
| `-version` | – | 打印版本号后退出（发布构建由 `-ldflags "-X main.version=…"` 注入，本地构建为 `dev`） |

**首次设置与重置密码**（服务运行中也可执行）：

```bash
switchyard setup-link -data ./data          # 打印首次设置链接（-new 换一个新链接，-token-only 只打印 token）
switchyard admin-password -data ./data      # 终端里提示输入两次新密码（不回显）
echo '新的管理密码' | switchyard admin-password -data ./data -username home   # 脚本用法：读 stdin 第一行
```

- 不写 `-data` 时依次尝试：`$SWITCHYARD_DATA_DIR` → `/var/lib/switchyard` → `/data`（后两个要有 `switchyard.db`）→ `./data`。
- 以 root 运行时会先切换到数据库文件的属主再打开数据库，不会留下 root 所有的 `-wal` / `-shm` 文件。
- `-data` 须与服务启动时的 `-data` 一致：目录不存在、或目录里没有 `switchyard.db`（且目录非空）时直接报错退出，不会悄悄新建一个空库；确需新建数据库请加 `-init`。
- `admin-password`：密码至少 8 个字符、最多 72 字节；`-username` 同时修改用户名。退出码：`0` 成功，`1` 数据库打开 / 写入失败，`2` 参数、用户名或密码不合法（含两次输入不一致）。重置后，所有已登录的浏览器会立刻退出登录（服务无需重启）。
- `setup-link`：退出码 `3` 表示已经设置过管理员账号（忘记密码请用 `admin-password`）。

**首次设置的安全性**：没有账号时，服务启动会生成一个随机设置令牌（24 小时有效、只能用一次，重启不会变），打印在终端 / 日志里。打开面板设置账号必须带这个链接里的 token（在服务器本机用 `127.0.0.1` 打开也一样，因为经过内网穿透或反向代理的访问看起来也像本机），防止别人抢先设置。过期后重启服务或运行 `switchyard setup-link` 会生成新的。登录、设置接口按 IP 限速（1 分钟内失败 5 次即暂停，响应带 `Retry-After`）。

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

## 旁路由模式（v0.5，设备上不用装任何东西）

把 Switchyard 当作局域网里的**旁路由**：设备只要把**网关**和 **DNS** 改成 Switchyard 主机的局域网 IP，它的流量就会被自动接管，按同一套分层规则分流（设备规则 → 节点规则 → 全局规则 → 默认出口）。手机、电视、游戏机这类没法填代理的设备也能用。代理账号（SOCKS5 / HTTP）照常可用，两种方式可以同时存在。

工作方式：sing-box 用 `tun` 入站（`auto_route` + `auto_redirect`，基于 nftables）接管转发过来的流量，DNS 由它直接应答（客户端写死别的 DNS 也会被接管），并嗅探 HTTP Host / TLS SNI 让域名规则生效；走节点的域名会**经该节点**解析（默认 `tcp://1.1.1.1`，防 DNS 污染）。设备按**来源 IP**（推荐）或 MAC 识别；不认识的设备按“未知设备策略”处理：`allow` = 走全局规则后用“未知设备默认出口”（默认直连），`block` = 全部拒绝（DNS 仍应答）。本机自己的流量（订阅更新、apt 等）不会被接管。

### 准备主机（只支持 Linux）

旁路由只能跑在局域网里的一台 **Linux** 机器上（树莓派、NAS、软路由、虚拟机均可；Docker Desktop / macOS / Windows 不行）。需要 root 或 `CAP_NET_ADMIN`、`/dev/net/tun`、开启 IP 转发；面板「旁路由」页的**主机检查**会逐项列出问题和修复命令。

```bash
# 一键安装时加 --gateway（或已安装时重新运行一次）：
curl -fsSL https://git.lingyu.org.cn/yanyu/proxy-router/raw/branch/main/install.sh | sudo bash -s -- --gateway
```

`--gateway` 会：写 `/etc/sysctl.d/99-switchyard.conf`（只开 `net.ipv4.ip_forward=1`；旁路由不需要 IPv6 转发，开了反而会让本机不再接受路由器通告、靠 SLAAC 拿到的 IPv6 过期后断开）、`modprobe tun`、在 FORWARD（Docker 主机上还有 DOCKER-USER）链放行 `sy-tun0`、在 INPUT 链放行被重定向的连接（`-m conntrack --ctstate DNAT -j ACCEPT`：旁路由把设备的 TCP 重定向到本机端口，走的是 INPUT，ufw 默认“拒绝入站”会让它们全部超时、只剩 DNS 正常）、主机上另有 nftables 防火墙（如 `/etc/nftables.conf` 里 policy drop 的 forward / input 链）时也往这些链里加放行规则、ufw 启用时加 `ufw route allow`，并让 systemd 服务可以使用 `/dev/net/tun`（`DeviceAllow`，同时保留 `AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE`）。撤销：`--no-gateway`。

Docker（必须 host 网络，ip_forward 要在**宿主机**上开）：

```bash
docker compose -f docker-compose.yml -f docker-compose.gateway.yml up -d
```

这些防火墙规则在每次服务启动时都会重新添加；ufw 想长期保存 INPUT 规则，可以把 `-A ufw-before-input -m conntrack --ctstate DNAT -j ACCEPT` 加到 `/etc/ufw/before.rules`。firewalld 默认已放行 DNAT 入站，但转发需要自己放行 `sy-tun0`。

装好后打开面板 →「旁路由」→ 打开开关。主机检查不通过时开关会保存但不生效，代理模式不受影响，问题解决后约 20 秒会自动开启；tun 启动失败时会自动回退到纯代理配置并在页面上提示原因——这时本机仍会在 `<旁路由 IP>:53` 上提供 DNS，网关指过来的设备还能上网，只是流量不再按规则分流。已经在正常运行的旁路由，如果某次改动后的新配置启动失败，会继续运行上一版配置，不会整网断开。

### 断网保护与不断网升级（v0.14）

- **断网保护（默认开启，「旁路由」页可关闭）**：Switchyard 重启、升级或异常退出时，局域网设备**断网而不是直接连出去**。原理是一张独立于服务进程的 nftables 表 `inet switchyard_guard`：来自局域网网段和已登记设备的 IPv4、目的地不是内网地址、又没有经过 `sy-tun0` 的**转发**流量一律丢弃；局域网内互访、本机自己的流量不受影响。宿主机网卡是网桥（Proxmox、Docker、开启 br_netfilter）时，网桥上其他虚拟机 / 容器经主路由上网的流量只是被桥接，不会被拦截。服务停止、崩溃、升级时这张表都保留；只有在面板关闭旁路由或断网保护、`--no-gateway`、卸载时才删除。需要 `nft` 命令（Debian/Ubuntu：`sudo apt install nftables`），缺少时主机检查会提示，装好后约 20 秒自动生效，也可以点断网保护旁的「重试」。查看：`sudo nft list table inet switchyard_guard`。只覆盖 IPv4（旁路由本来也只接管 IPv4）。
- **只返回 IPv4 地址（防止 IPv6 绕过，v0.19，默认关闭，「旁路由」页开启）**：主路由给设备发了 IPv6 时，设备可能拿到 IPv6 地址后绕过旁路由直接连出去（真实 IP 暴露）。开启后，旁路由给接管的设备解析域名时只返回 IPv4 地址，设备只能走旁路由。主机检查提示「局域网有 IPv6」时建议开启。
- **升级不断网**：用安装脚本升级（命令行 `--upgrade` 或面板一键升级）时，旧版本退出前把正在运行的 sing-box 交给新版本**接管**，不重启它；新版本生成的配置和自带的 sing-box 都没变时，设备完全感觉不到。配置或 sing-box 版本变了会重启一次 sing-box（约 1–2 秒，期间有断网保护兜底）。从没有这个功能的旧版本升上来的那一次仍会重启一次。
- **停电后主路由启动比这台机器慢**：还没拿到局域网地址时，断网保护先按上次的网段生效；拿到地址后旁路由会自动开启，不用手动操作。局域网网段变了也会自动更新。
- **没影响到代理配置的修改**（比如给设备改名）不会重启 sing-box，也不会断开连接。想强制重启，点「系统设置 → 运行状态 → 重新应用配置」。
- 普通的 `systemctl stop / restart`、关机照常停止 sing-box；Switchyard 崩溃或卡死后，服务单元的 `switchyard reap-sing-box` 会把留下的 sing-box 一并停掉。

### 让设备走旁路由

- **单台设备**：在设备的网络设置里改成“手动 / 静态”，网关和 DNS 都填 Switchyard 的 IP（例如 `192.168.1.5`），IP 和子网掩码照旧。
  - iPhone / iPad：设置 → 无线局域网 → ⓘ → 配置 IP 手动（路由器 = 旁路由 IP）、配置 DNS 手动；
  - Android：WLAN → 修改网络 → 高级 → IP 设置“静态”，网关、DNS 1 填旁路由 IP；
  - Windows：设置 → 网络 → 编辑 IP 分配 / DNS 服务器分配；macOS：系统设置 → 网络 → 详细信息 → TCP/IP（路由器）与 DNS。
- **整个局域网**：在主路由的 DHCP 设置里把“默认网关”和“DNS 服务器”都下发成旁路由 IP，所有设备重新连 Wi-Fi 后生效。常见位置：OpenWrt「网络 → 接口 → LAN → DHCP 服务器 → 高级设置 → DHCP 选项」填 `3,192.168.1.5` 和 `6,192.168.1.5`；华硕「内部网络 → DHCP 服务器」；小米 / 华为 / TP-Link 多数机型不能改网关，只能逐台设备手动设置。
- **固定 IP**：设备按 IP 识别，请在主路由上给这些设备做 **DHCP 静态分配（IP 与 MAC 绑定）**，否则 IP 变了就会被当成未知设备。也可以给设备填 MAC 作为补充（只在 ARP 表里有记录时可靠）。
- **发现的设备**：已经把网关指过来、但还没登记的设备会出现在「发现的设备」里，可以一键添加。
- **IPv6**：如果主路由开着 IPv6，客户端的 IPv6 流量（包括 DNS）会直接走主路由、绕过旁路由。需要完整分流时请在客户端或主路由上关闭 IPv6。

### 回滚

把设备（或主路由 DHCP）的网关和 DNS 改回主路由即可，立即恢复。在面板关掉「旁路由」开关会移除 tun 和 nftables 规则；如果 sing-box 被强杀导致设备断网，重启服务（`systemctl restart switchyard`）或执行 `nft delete table inet sing-box` 即可恢复。

## 中转机（v0.7）

有些节点在家里连不上：比如只允许海外 IP 连接的 SOCKS5、只有海外服务器才能解析的域名、或者被本地网络干扰的地址。加一台**你自己的海外服务器（VPS）做中转机**：Switchyard 通过 SSH 登录上去自动装好中转服务，之后把这些节点设成「经由中转机」，流量就变成 **Switchyard → 中转机 → 节点 → 互联网**。中转机本身也可以直接当出口用（从中转机的 IP 出网）。

操作全部在面板里完成：「中转机」→ 添加中转机 → 填服务器地址、SSH 用户名和密码（或私钥）→ 连接检查（第一次连接会显示服务器指纹，确认即可）→ 一键部署 → 选择哪些节点经由它（可以「自动检测哪些节点需要中转」：分别测直连和经中转机，给出建议）。

**服务器详情是一个页面（v0.18）**：「我的服务器」里点服务器名字（或卡片上的「修改协议」「分享」、⋯ →「详情」）会打开 `/servers/<编号>`，不再是侧边抽屉上面再叠弹框。页面上依次是：**部署**（部署 / 升级 / 卸载的进度、出错原因和修复按钮都直接显示在这里）、**出口协议**（生成的节点、分享、经过哪台中转；点「修改协议」在原地展开编辑，改完「只保存」或「保存并部署」）、**中转**（开关、中转地址、「选择经由它的节点」也在原地展开），以及**概况**、**设置**（防火墙、内网访问、出口 DNS）和**套餐与流量**。右上角是「部署」「检测」，⋯ 里有编辑登录信息、接管旧安装、卸载服务和删除。有没保存的修改时离开页面会先提醒。

**要求**

- Linux VPS，使用 **systemd**（OpenVZ / LXC 这类容器 VPS 不支持），CPU 为 x86_64 或 arm64；
- root 账号，或能使用 sudo 的账号（sudo 需要密码时在「不是 root 账号？」里填写）；
- 服务器上有 `sha256sum tar gzip useradd systemctl`（常见发行版默认都有），`/opt` 至少 200 MB 空闲；
- **云服务商的「安全组 / 防火墙」必须放行面板上显示的端口（TCP 和 UDP）**。服务器系统里的 ufw / firewalld 会自动放行，但云控制台里的安全组 Switchyard 改不了；部署结束时如果提示「本机连不上」，几乎都是这个原因，放行后点「我已放行，重新测试」。
- **NAT 机器**（v0.21，服务商只给一个域名和几个端口）：在「登录服务器」这一步打开「这是 NAT 机器」，一组一组地填可用端口：左边是外网端口（从外面连的），右边是内网端口（这台机器自己的），一样时右边可以不填，连续的端口写成 `30001-30010`。填反了点「内外网对调」。协议和中转只会用这些端口，不会随机。「端口与防火墙」这一步和服务器详情页会列出要添加的端口映射，并标出哪些要加 UDP。以后可以在服务器详情的「设置」里改，改完重新部署。
- **国内连不上的机器**（v0.27）：有些机器的域名只在国外能解析，或者 IP 在国内不通。在「登录服务器」这一步把「连接方式」选成另一台你已有、能连上它的服务器（要保存了 SSH 凭据），登录、安装、升级和用量同步都从那台走。「上网流量也经由它中转」也要打开，不然生成的节点还是从家里直接连，用不了。v0.28 起订阅里的节点也经由中转，但要看客户端：
  - **Clash（mihomo）和 sing-box** 会自动先连中转。每个订阅用户在中转机上有自己的密钥，只能连到他能用的那些出口服务器；流量只在出口计一次，停用、到期或超额后密钥会从中转机上删掉。
  - **Shadowrocket、Quantumult X 和分享链接** 带不了中转，节点仍是直接连接，在国内可能连不上。订阅用户详情里会提示。
  - 中转机为此多用一个「订阅中转」端口，需要时自动重新部署（升级到 v0.28 后也会有一次，中转断一两秒；要保存了 SSH 凭据，否则到它的页面点「立即部署」）。端口连不上会在「流量与用量」页提醒，请到云厂商的安全组放行 TCP 和 UDP；NAT 机器要多留一个 1024 以上的端口。
  - Clash 里，Hysteria2、TUIC 这类用 UDP 的协议只有在服务器地址是 IP 时才能经由中转；地址是域名的，请加一个 TCP 类的协议（如 VLESS Reality）。sing-box 里的 NaiveProxy 也一样。外部订阅的节点在订阅里不带中转。
- 两边时间误差要在 30 秒以内（shadowsocks-2022 的要求），连接检查会提示；服务器上执行 `timedatectl set-ntp true` 即可。

**装了什么、在哪里**：sing-box（版本与本程序自带的相同，下载后用固定的 sha256 校验）装在 `/opt/switchyard-relay/`，配置在 `/etc/switchyard-relay/config.json`（只有 root 和 `sy-relay` 组可读），状态目录 `/var/lib/switchyard-relay`，以专用系统用户 `sy-relay` 运行的 systemd 服务 `switchyard-relay`（崩溃或重启后自动拉起）。协议是 shadowsocks-2022（`2022-blake3-aes-128-gcm`，随机密钥，支持 UDP），默认在 20000-60000 之间随机选一个端口。面板下载不了 GitHub 时：在「设置」里填「GitHub 下载加速前缀」（如 `https://ghfast.top/`），或在部署失败时点「让中转机自己下载」，或在「系统」页手动上传 `sing-box-1.14.6-linux-<arch>.tar.gz`。

**安全**：SSH 密码 / 私钥**默认不保存**，只在部署时使用（之后升级、卸载需要重新输入）；勾选「保存 SSH 凭据」后会加密保存在本机数据库里（密钥文件 `data/relay-secret.key`）。密码、私钥和中转密钥不会出现在日志、命令行或接口返回里。服务器指纹首次连接时记下，以后变化会拒绝连接并提示（服务器重装过可以「重新信任」）。

**不会偷偷直连**：中转机停用、连不上或被卸载时，经由它的节点会连接失败，**不会自动改为直连**；要恢复直连，请在节点上「取消中转」。

**卸载**：中转机卡片 →「卸载」，会停止并删除服务器上的服务、`/opt/switchyard-relay`、`/etc/switchyard-relay`、`/var/lib/switchyard-relay`、`sy-relay` 用户和 Switchyard 自己添加的防火墙规则（部署前就已存在的同端口规则不会被删）；删除中转机记录时可以选择同时卸载。

## 订阅、用量工作台、外部订阅（v0.10）

把「我的服务器」分享给手机、电脑或家人用：

- **订阅用户**：「订阅」页 → 新建用户。每个人在每台服务器上有**自己的密码**，停用一个人只影响他自己；改动后 Switchyard 会自动重新部署保存了 SSH 凭据的服务器（没保存凭据的会显示「立即部署」）。部署失败会自动重试，连续失败 3 次会出现提醒「用户改动没送到」。卸载失败或中途取消的服务器不会再自动部署，之后有改动要送时也会出现这个提醒：不用了就重新卸载，还要用就点「立即部署」。Shadowsocks 和 Snell 入站不支持多用户，不会进订阅。
- **订阅链接**由本机的订阅端口（默认 `8881`）提供：`http://<地址>:8881/sub/<token>` 按客户端自动给出格式，也可以直接用 `/clash`、`/shadowrocket`（规则配置，节点另用 `/sub/<token>` 订阅）、`/quanx`、`/singbox`、`/links`。在外面也要更新订阅的话，需要公网 IP 加端口映射、DDNS、反向代理或内网穿透，并在「设置 → 订阅地址」里填对外地址。用 nginx 反向代理时只转发订阅端口的 `/sub/` 路径（不要把 8880 面板暴露出去），并在「设置 → 高级 → 可信反向代理」里填 nginx 的地址（同一台机器就是 `127.0.0.1` 和 `::1`），这样订阅限速和拉取记录按真实来源 IP 计算。只认 `X-Forwarded-For`（必须像下面这样追加），只影响订阅端口；用 frp tcp、ssh 端口转发这类不加请求头的转发时不要填 `127.0.0.1`：

  ```nginx
  location /sub/ {
      proxy_pass http://127.0.0.1:8881;
      proxy_set_header Host $host;
      proxy_set_header X-Forwarded-Proto $scheme;
      proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
  }
  ```
- **规则库**：「分流规则 → 规则库」内置 17 个类别：局域网与固定直连、AI 服务、AI 登录与验证、广告与跟踪、流媒体、Google、苹果推送通知、国内网站与游戏下载、BT 与 PT 网站、网络测速、金融与加密货币、社交通讯、开发工具、游戏、微软、苹果、更多国内网站（约 10 万个，放最后兜底；Shadowrocket 和 Quantumult X 的订阅不带它）。同一个网站属于几个类别时，以排在前面的为准（Gemini 归 AI 服务，其他 Google 网站归 Google）。类别是只读的，点开能查看和搜索里面有哪些网站；放着不会生效，在设备规则、全局规则或规则方案里选中并指定出口后才起作用。想加自己的网站，建一个自己的规则集，在同一条规则里一起选上即可。清单随程序自带，不依赖 GitHub，每天在后台自动更新一次（先直连，失败再用「下载加速」）。
  v0.21 及以前的 `lib-…` 规则集不再更新，也不会被自动替换：还在用它们的页面顶部会有「对比并切换」，先列出哪些网站的出口会变，确认后再替换。
  也可以点「导入 Clash 规则」粘贴整份 Clash 配置或规则列表：按原来的顺序自动拆成一组规则集（标着序号、原分组和建议出口），同样需要你在规则里选用；放不进规则集的 GEOSITE / RULE-SET 等会告诉你该补在哪个位置。
- **规则方案**：规则只写一份，自动转换成 Clash / Shadowrocket / Quantumult X / sing-box 的写法；转换不了的条件会整条跳过并在预览里提示。geosite 和自定义规则集由本机转换成各家格式；自己写的规则集里的端口、TCP/UDP、组合条件和域名正则，Clash 能用，Shadowrocket 和 Quantumult X 用不了，预览里会写明跳过了几条。
  v0.18 起「分流规则 → 规则方案」里点「新建规则方案」或一个方案的「编辑」，会打开一个单独的页面（不再是弹框）：上面是名字和「接上全局规则」，然后是「分组」（点一个分组直接在下面展开修改），再是「规则」。规则有两种看法：**按顺序**（真正的生效顺序：前置全局 → 本方案规则 → 后置全局 → 外部订阅 → 最后兜底，点一条直接在下面改、拖动调整顺序）和**按分组**（按出口归类，每个分组一张卡片，编号还是真实顺序，「加一条到这里」直接新建走这个分组的规则）。选出口时最后一项「＋ 新建分组…」可以当场建一个分组，填好点「完成」就自动选上。所有修改点底部「保存并生效」一次保存（同一份规则在别的页面或浏览器里改过时，会先问你要不要覆盖）；右侧有规则体检、客户端里会看到的分组和谁在用这个方案。
  v0.19 起方案里有「防 DNS 泄露（GEOIP 不在本地解析域名）」：开启后 Clash / Shadowrocket 的 GEOIP 规则带上 `no-resolve`，没被前面域名规则认出的网站不会先在手机本地查一次 DNS（否则运营商或国内 DNS 能看到你访问了哪些网站）。代价是：没被前面域名规则认出的国内网站可能走代理（不影响能不能用，只是可能绕远）。新建的方案默认开启，旧方案保持关闭（「配置拓扑 → 风险检查」会提示一键开启）。v0.26 起 Quantumult X 也支持：它没有 `no-resolve`，改为在域名规则后面加一条 `HOST-KEYWORD,.`，把其余域名直接交给最终出口；同时本地查询改用加密 DNS（阿里、腾讯）。客户端里已有的配置要在「配置文件 → 下载」里重新下载一次才会变。Quantumult X 自带的「分流匹配优化」默认开着，会让更精确的域名规则先匹配；想严格按方案里的顺序，在它的设置里关掉。
  v0.20 起规则方案也能给设备用，入口从「订阅」移到「分流规则 → 规则方案」，见下面的「设备使用规则方案」。
- **推荐给手机的协议**：「Trojan · 自己的域名」——域名解析到服务器后自动申请正式证书，非 Trojan 的访问会看到一个普通网页（nginx 伪装站）。
- **用量工作台**：每台服务器上部署一个很小的采集程序 `sy-agent`（不开放任何端口），Switchyard 每 15 分钟通过 SSH 同步一次（需要保存 SSH 凭据）。按用户 / 服务器看趋势，设置每月额度和到期时间：超额或到期会自动暂停（重置日选「不重置」时用量一直累计），客户端里能看到已用 / 剩余流量。提醒包括：流量快用完、快到期、疑似共享、VPS 月流量快超、用户改动没送到服务器、采集中断、证书快过期、外部订阅异常。数字是近似值（极短的连接可能漏记）。
- **外部订阅**：添加机场等第三方订阅，定时自动更新节点；Clash / sing-box 订阅的规则也会导入，**永远排在我们自己的规则之后**。对方的策略组可以在「策略组对照」里改成我们的出口。订阅里消失但还在被使用的节点会被停用，不会直接删除。默认不会把外部节点放进别人的订阅（机场通常不允许转给别人）。
- **下载订阅经由 / 节点经由中转机**（「节点 → 粘贴导入 → 高级」和「外部订阅 → 编辑」里是两个独立的选项）：「下载订阅经由」只影响面板去拿节点列表这一步，适合订阅地址在面板所在的机器上打不开（比如机场封了家里的 IP）——面板用这台服务器保存的 SSH 凭据登录上去，从那里下载；只能选保存了凭据、确认过主机指纹的服务器，失败时不会偷偷改成直接下载。「节点经由中转机」影响以后每次通过这些节点上网（都先经过选中的中转机）。
- **接管旧服务器**：用 Trojan 一键脚本（trojan-gfw / trojan-quickstart / Xray 版）装过的服务器，在服务器卡片上点「接管旧安装」：识别域名和旧密码，旧密码变成「旧客户端」订阅用户，老客户端不用改（SNI 要是这个域名，脚本生成的配置都是）。v0.28 起不用重装、也不用手动改 nginx：旧证书还有效就直接沿用，准备工作都在旧服务运行时做，只在切换时断开几秒；确认新服务的证书真的有效才停用旧服务，否则自动恢复并说明原因。添加服务器时发现旧安装会直接提示接管。想换回去：⋯ →「卸载服务」，再到服务器上运行 `systemctl enable --now trojan`（trojan-quickstart、Xray 版换成它的服务名，接管时会显示；新版独立脚本不能这样换回去，只有配置备份）。点了「准备接管」就要把部署做完，在那之前对订阅用户的改动送不到这台服务器；不想接管了就把「Trojan · 自己的域名」换成别的协议（不要用 443 端口）再部署，或者删除这台服务器的记录。旧证书的自动续期已经停掉，长期换回去要自己续期。

### 设备使用规则方案（v0.20）

同一个规则方案可以同时给订阅用户和设备用：在设备详情的「分流规则」标签最上面选一个方案，它的规则排在这台设备自己的规则后面、节点规则前面。改方案时，用它的设备立即生效，订阅用户下次更新订阅时生效。

订阅由客户端选节点，设备由 Switchyard 选，所以方案里的出口在设备上这样用：

| 方案里的出口 | 用在设备上 |
|---|---|
| 直连 / 拦截 | 一样 |
| 节点选择、自动选择 | 这台设备的默认出口（含备用节点） |
| 服务器、外部订阅 | 它下面能用的节点，坏了自动换下一个；默认出口也在其中时优先用它 |
| 故障转移分组 | 按顺序用第一个能用的 |
| 自动测速、负载均衡分组 | 用延迟最低的。正在用的节点没坏时，要连续约 1 分钟明显更快（至少快 50 ms 且快 30%）才换，避免频繁断开连接 |
| 手动选择分组 | 第一个有节点的成员 |

- 每条规则最多用 9 个节点（1 主 8 备）。「按名字自动加入」在设备上也会算上你手动添加的节点。
- **不会偷偷直连**：出口里一个节点都没有时，这部分流量会被拦截；分组里排在节点后面的「直连」在设备上不起作用。「配置拓扑 → 风险检查」会列出这些规则。
- 兜底出口、「接上全局规则」和「防 DNS 泄露」只影响订阅；设备用自己的默认出口和「继承全局规则」。
- 有设备在用的方案不能删除；被方案引用的规则集也不能删除。

### 自定义分组（v0.17）

订阅下来默认只有「节点选择」「自动选择」两个分组。想要更多分组（比如单独一个「AI」分组只用美国节点），在「分流规则 → 规则方案」里编辑一个方案，在方案页面的「分组」里设置（v0.18 起分组直接在页面里展开编辑，不再弹框）：

- **新建分组**：起个名字，选类型——手动选择、自动测速（选延迟最低）、故障转移（按顺序用第一个能用的）、负载均衡（分散到多个节点）。也可以先点「常用模板」（AI 服务、流媒体、香港 / 台湾 / 日本 / 新加坡 / 美国、自动故障转移）再改。
- **成员**：可以选内置分组（节点选择、自动选择、直连、拦截）、整台服务器、单个节点、整个外部订阅，或者另一个分组（分组之间不能互相包含）。
- **按名字自动加入**：比如「名字包含」填 `美国`、`US`，「名字不含」填 `家宽`，订阅里名字符合的节点会自动进这个分组，以后新增的节点也会自动加入。不分大小写；英文关键词按整词算，`US` 能找到「US 01」「lisa-us-600g」，但不会把「Russia」「Australia」算进来。
- **在规则里用**：规则的出口（和兜底出口）里会出现「分组 · AI」。例子：新建「AI」分组（自动测速，名字包含 `美国` / `US`），再加一条规则「我的规则集 → AI 服务 → 出口 分组 · AI」，ChatGPT、Claude 就只走美国节点。
- 每个人只会拿到自己能用的节点：分组里某台服务器这个人用不了，它就不会出现；分组里没有能用的节点时会改走「自动选择」或「节点选择」，不会变成直连，预览里会提示。sing-box 不支持故障转移 / 负载均衡，会自动改成自动测速。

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

域名后缀 `openai.com` 同时匹配 `openai.com` 和 `*.openai.com`。端口范围写作 `1000:2000`、`:3000`、`4000:`。geosite / geoip 名称来自 SagerNet 的 sing-geosite / sing-geoip 规则集（如 `cn`、`netflix`、`private`），程序没有自带的，首次使用时由 Switchyard 下载到本机，之后自动更新（下载地址在“设置”中配置；GitHub 连不上时请开启「下载加速」，或者把「规则集下载出口」选成一个节点）。规则集没下载好之前，改动会先保存、暂不生效，页面上会写明是哪个规则集，网络继续按原来的配置运行；下载好后自动生效。一直下载不下来，就检查它的地址，或者先从规则里去掉它。

**注意：`IP 段` 和 `geoip` 只对目标本身是 IP 的连接生效。** Switchyard 不会为了匹配 IP 规则而去解析域名——客户端用 `socks5h://` 或 HTTP 代理发来的域名请求，只会被域名类条件匹配。若客户端自己先解析再发 IP（如 `socks5://`），sing-box 会嗅探 TLS SNI / HTTP Host 恢复域名，此时域名规则和 IP 规则都可能命中。“规则测试”功能会把这类不确定的情况标出来。嗅探只对 IP 目标进行：目标是域名时，按客户端请求的域名匹配，不会被伪造的 Host / SNI 绕过。

### 分层规则（v0.4）

除了设备自己的规则，还可以给**节点**和**全局**各配一份规则（规则写法与设备规则完全相同）。每台设备实际生效的是按下面顺序拼接成的一份列表，**仍然是第一条命中即生效**：

1. **设备规则**：这台设备自己的规则，优先级最高；
2. **规则方案**（v0.20）：设备选用的方案，没选就没有这一层，见「设备使用规则方案」；
3. **节点规则**：仅当设备的默认出口是该节点、且设备开启了“继承节点规则”时才生效（例如“凡是默认走香港节点的设备：奈飞直连、广告拦截”）；只有默认出口那个节点的规则会生效，规则里引用到的其它节点的规则不会生效；节点停用时它的规则照样生效；
4. **全局规则**：所有开启了“继承全局规则”的设备都会用；
5. **默认出口**：以上都没命中时生效。

两个继承开关默认都打开（老设备升级后也是打开的）。拼接就是简单的前后连接，不去重、也不按条件覆盖：设备规则永远排在节点规则前面，节点规则永远排在全局规则前面。“规则测试”和“检测连接”会显示命中的是哪一层（`device` / `profile` / `node` / `global` / `default`）以及第几条。被其它节点的规则或全局规则引用的节点不能删除。相关接口：`PUT /api/nodes/{id}/rules`、`GET|PUT /api/rules/global`、`GET /api/devices/{id}/effective-rules`，详见 `docs/API.md` 的 “Layered rules (v0.4)” 一节。

### 待处理请求（v0.25）

「待处理请求」页列出三类网站，由你决定加到哪条规则：**没有规则**（只走了默认出口）、**被拦截**、**连接失败**（同一个域名失败 2 次以上）。

- **默认关闭**，在页面上选设备后才记录。只包括流量经过这台机器的设备（代理端口和旁路由）；走旁路由但没登记的设备可以单独勾选「其他设备」。订阅用户直接连接你的服务器，这里看不到。
- 只记录域名（或 IP）、设备、次数和时间，不记录网页内容和完整网址。7 天没再出现就自动删除；关闭记录或取消某台设备，它的记录立即删除；备份里不含这些记录。
- 同一个网站的子域名合并成一条。「加入规则」可以选整个网站或单个域名，加到规则方案、这台设备或全局规则，单独选出口，或者和已有的分类走一样的出口。
- 选好的先放在「待生效」，点「预览并生效」后一起保存，只应用一次配置。预览会写明影响哪些设备和订阅用户；前面还有别的规则先命中时会提醒。
- 没有规则的网站加到列表最后（备注「待处理请求」）；被拦截的加到最前面（备注「待处理请求（优先）」）；跟着分类走的放在该分类前面（备注「补充：分类名」），内置分类本身不变，升级也不会丢。
- 同一份规则里一个网站只有一个出口，后选的算数；单独选过出口的子域名优先于整个网站。你自己写的规则不会被移动。
- 「忽略」的网站不再记录，可以在页面底部恢复。

数据来自 sing-box 自己的日志接口，不改它的配置，也不影响网速。接口见 `docs/API.md` 的 “待处理请求 (v0.25)” 一节。

### 备用节点（v0.16）

设备的默认出口、以及任意一条走节点（或中转机）的规则（设备规则、节点规则、全局前置 / 后置规则），都可以按顺序添加 **备用 1、备用 2 … 备用 8**：

- **主节点坏了自动切到备用 1**（备用 1 也坏了就切到备用 2，依此类推）；主节点**恢复后自动切回**。连续 2 次检测失败才算坏、连续 2 次检测成功才算恢复，避免来回抖动；大约每 20 秒检测一次。
- **全部不可用时仍走主节点（连接失败），不会改走直连**，旁路由下被代理域名的 DNS 也不会改走本地解析，断网保护的语义不变。
- 切换不重启 sing-box，只断开切走那个节点上的旧连接，让设备立即重连；每次切换都会写日志。停用的备用节点不会被选中。
- 不添加备用节点时和以前完全一样，只走一个出口。备用节点只能是节点或中转机，不能是直连 / 拦截；被用作备用节点的节点、中转机不能删除（会提示「设备 X（备用）」）。

当前用的是哪一个可在 `GET /api/failover` 查看，详见 `docs/API.md` 的 “备用节点 / failover (v0.16)” 一节。

**安全：** 所有设备访问路由器本机（`localhost`、`127.0.0.0/8`、`::1`，以及代理监听 IP、Clash API IP）一律拒绝，先于任何设备规则。注意：解析到回环地址的其它域名不在此列（服务端不做 DNS 解析）；代理监听 `0.0.0.0` / `::` 时，本机的 LAN 地址也不在此列——管理面板请只监听回环或可信网卡。

### 在页面上编辑规则、代码模式与实时网速（v0.16）

- **设备的分流规则**：设备详情页顶部有单独的「分流规则」标签（地址 `/devices/<编号>?tab=rules`），设备列表卡片的菜单和「N 条分流规则」链接也能直接进入。「上网方式」标签只保留默认出口等基本设置。
- **直接在页面上改**：设备规则、节点规则（`/nodes/<编号>/rules`）和全局前置 / 后置规则用同一个编辑器。点一条规则就在它下方展开编辑，不再弹窗；可以拖动排序、启用 / 停用、加备注和备用节点，上方的快速添加、规则测试照常可用。改完点「保存并生效」，或「撤销修改」放弃。
- **可视化 / 代码两种模式随时切换**：代码模式支持 YAML（默认，带中文注释）和 JSON，内容就是 `{"rules": [...]}`，字段名和接口完全一致（`match`、`outbound`、`backups`、`enabled`、`note`，全局规则另有 `stage`）。编辑器会补全字段名和可选值、鼠标停在字段上显示说明、写错时标出第几行；代码有错时不能切回可视化，会提示「第 N 行」哪里不对。
- **示例与字段说明**：代码模式右侧的「示例」为每种条件（域名、域名后缀、关键字、正则、geosite、geoip、IP 段、局域网地址、规则集、端口 / 端口范围、来源 IP / 端口、网络类型、IP 版本、流量类型、客户端、取反、且 / 或组合）和每种出口（直连、拦截、静默拦截、节点、中转机、备用节点、先停用、前置全局规则）各准备了一条，可一键插入或复制；「字段说明」列出每个字段的作用、可选值和默认值。
- **实时网速**：设备详情页标题旁显示这台设备当前的上传 / 下载速度（↑ / ↓，每 2 秒刷新，附最近 2 分钟的小曲线），设备列表和概览里也会显示。只统计经过本机代理端口或旁路由的流量；打开设备页时后台改为每 2 秒读取一次 sing-box 的连接列表，关掉页面后约 15 秒内恢复每 10 秒一次。接口是 `GET /api/devices/activity` 的 `upRate` / `downRate`（字节 / 秒），详见 `docs/API.md` 的 “实时网速 / live device speed (v0.16)” 一节。

### 实时推送、节点流量与流量额度（v0.16）

- **实时推送，不再轮询**：网页和后台之间保持一条 WebSocket 连接（`/api/live`），设备网速、整个旁路由的上传 / 下载、每个节点的流量、备用节点状态和提醒有变化就直接推过来。有页面在看这些数字时，后台每 2 秒读一次 sing-box 的连接列表；没人看时恢复每 10 秒一次，不会额外占用资源。连不上 WebSocket 时（比如反向代理没开 Upgrade）网页会自动改回定时刷新，侧栏显示「轮询」；已经连上过、只是 Switchyard 重启或电脑休眠时会自动重连（显示「重连中…」）。数字暂时没更新时会变淡并标出「数据已过期」，不会把旧网速当成现在的。
- **整机流量**：控制台显示经过 Switchyard 的总上传 / 下载速度和今日流量（直连 / 走节点分开看），数字来自 sing-box 自己的累计计数，是准确值。
- **节点流量**：每个节点（含中转机、直连）的实时速度、今日和最近 24 小时 / 7 天 / 30 天 / 90 天的流量。备用节点组记在实际在用的那个节点上；经过中转机的节点另外记一份「中转」流量。连接结束前最后一点流量会算回它用的节点；两次采样之间开了又关掉的短连接只能算进总数，显示为「短连接 / 未归属」。数据每 10 分钟按小时写一次数据库，重启不丢。
- **本机流量和额度**：读取这台机器网卡的收发字节（只支持 Linux，默认用默认路由的网卡，可以改），按计费周期统计。注意：旁路由只有一个网口时，局域网设备的流量进出都经过它，所以入站、出站都包含代理流量——这正是云服务商计量的数字。
- **流量额度提醒（服务器和本机都能设）**：每月额度（GB）、重置日、计费方式——「入站+出站合计」「仅出站」（Google Cloud 等只对出站收费，入站免费）或「仅入站」，以及提醒阈值（默认 80% 提醒、95% 严重，最多 4 个）。还会按目前的速度估算本期用量，预计超额时也会提醒。提醒出现在控制台和「流量与用量」页。
- **反向代理**：用 nginx 等转发面板时，要让 `/api/live` 能升级成 WebSocket，否则会自动降级为定时刷新：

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

  接口说明见 `docs/API.md` 的「实时推送 /api/live」和「流量统计 / 流量额度」两节。

## 路线图

- **M1（当前）**：节点导入与管理、设备 + 有序规则、单份 sing-box 配置编译 / 校验 / 回滚、配置版本、测速、规则测试器。
- **M2**：订阅（定时更新、过滤、去重）；节点组（手动选择 / 自动测速 / 故障转移，成员支持正则）；总览页显示每设备实时速率、今日流量、活动连接。
- **M3**：更多接入方式——透明网关（v0.5 已实现：旁路由，tun + auto_redirect，按 IP / MAC 识别设备）、WireGuard 接入（面板生成 peer 配置和二维码）；规则模板与继承。
- **M4**：流量历史（按设备、按节点）；可选 dae 编译后端。（配置备份与迁移已在 v0.15 提供）

## 发布

发布由 Gitea Actions 完成（`.gitea/workflows/`）：

- `ci.yml`：推送到 `main` 和每个 PR 时运行 Go `vet` + `test`、前端 `typecheck` + `test` + `build`，以及 `install.sh` 的 ShellCheck。
- `release.yml`：推送 `v*.*.*` 标签时，构建一次前端 → `make release` 交叉编译 linux/amd64 + linux/arm64 → 上传构建产物 → 创建 Gitea Release 并上传 `switchyard_<版本>_linux_<架构>.tar.gz` 和 `checksums.txt`（Release 已存在时复用并替换同名附件，可重复运行）。标签带 `-`（如 `v0.4.0-rc.1`）发布为预发布版本，`install.sh` 默认的“最新版”不会选到它。手动 *Run workflow* 只构建并上传产物，不发布。

```bash
git tag v0.3.0 && git push origin v0.3.0
```

Docker 镜像任务依赖构建任务（`needs: build`）：测试失败或 Release 没发布成功时不会推镜像。

本地打包（需要先 `make web`；会从 GitHub 下载 sing-box，慢的话设 `GITHUB_MIRROR`）：

```bash
make web
make release VERSION=v0.3.0                       # 产物在 dist/
make release GITHUB_MIRROR=https://ghfast.top/    # 通过镜像下载 sing-box
```

- 下载的 sing-box 压缩包必须和 Makefile 里固定的官方 sha256（`SING_BOX_SHA256_amd64` / `SING_BOX_SHA256_arm64`）一致，镜像或缓存（`SING_BOX_CACHE`）被篡改会直接失败；升级 `SING_BOX_VERSION` 时同时更新这两个值（取自 GitHub Release 附件的 digest）。
- 打包可复现：GNU tar 固定文件顺序、属主（0/0）和时间（`SOURCE_DATE_EPOCH`，默认取最后一次提交时间），gzip 用 `-n`，同一提交重复运行得到相同的 sha256。macOS 上需要 `brew install gnu-tar`（自动使用 `gtar`），否则只打印警告、产物不可复现。
- 重复运行发布时，内容没变的附件直接跳过，`checksums.txt` 最后上传，安装脚本不会读到和安装包对不上的校验文件。

每个安装包解压为 `switchyard_<版本>_linux_<架构>/`，内含 `switchyard`、`sing-box`（`SING_BOX_VERSION`，默认 1.14.6）、`README.md`、`install.sh`。版本号通过 `-ldflags "-X main.version=…"` 注入，`switchyard -version` 可查看。

仓库 **设置 → Actions → 密钥** 中按需配置：

| 密钥 | 必需 | 说明 |
|---|---|---|
| `RELEASE_TOKEN` | 否 | 创建 Release 用的访问令牌（`write:repository`）；不配则用 Actions 自带的 `gitea.token` |
| `REGISTRY_USERNAME` | Docker 镜像需要 | 对 `yanyu` 有写权限的 Gitea 用户名 |
| `REGISTRY_TOKEN` | Docker 镜像需要 | 该用户的访问令牌，勾选 `write:package`（自带令牌推不了软件包）。不配置时跳过镜像构建 |

可选的 **变量**：`GITHUB_MIRROR`（sing-box 下载前缀）、`SING_BOX_IMAGE`（`ghcr.io/sagernet/sing-box:v1.14.6` 的镜像地址，ghcr 慢时用）。镜像标签：`<版本>`、`<主.次>`、`latest`（预发布只打 `<版本>`）。

## API

HTTP API 见 [docs/API.md](docs/API.md)。
