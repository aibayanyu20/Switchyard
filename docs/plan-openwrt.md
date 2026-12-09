# 方案：Switchyard 固件版（OpenWrt + Switchyard，默认主路由）

状态：设计稿（未实现） · 日期：2026-12-04

## 0. 结论与已确定的方向

| # | 问题 | 决定 |
|---|---|---|
| 1 | 底层系统 | **不自己做系统**。以官方 OpenWrt 为底座，用 ImageBuilder 打出「OpenWrt + Switchyard」镜像。驱动、PPPoE、DHCP、NAT、Wi-Fi、failsafe、sysupgrade 都用 OpenWrt 的 |
| 2 | 一套代码还是两套 | **一套代码、一个二进制**。启动时识别平台（`/etc/openwrt_release`），只在 OpenWrt 上换默认值和宿主机适配；普通 Linux / Docker 的行为一点不变，日常测试照旧 |
| 3 | 固件里的默认模式 | **主路由**，透明接管默认打开；**旁路由**在面板里手动切换 |
| 4 | 首批硬件 | x86_64（软路由、PVE / ESXi 虚拟机）和 aarch64（R4S / R5S / R6S 这类 ARM64 盒子）。内存 ≥ 512 MB、存储 ≥ 256 MB。不支持 MIPS / 小闪存家用路由器 |
| 5 | 终端 | OpenWrt 自带的 SSH（dropbear）、串口控制台、failsafe 恢复模式全部保留；另加 `switchyard rescue` 一条命令恢复上网 |
| 6 | WAN 设置（PPPoE 等） | 第一期交给 LuCI，不在 Switchyard 面板里做 |

名词：代码里的 `gateway` 一直指「tun 透明接管」（`internal/compiler/gateway.go`）。本文把它叫**透明接管**；**主路由 / 旁路由**说的是这台机器在网络里的位置。两种位置下透明接管的实现相同，区别在网卡、DNS、防火墙、IPv6 由谁负责。

## 1. 目标

1. 下载一个镜像，刷进软路由或导入虚拟机，开机后插上 WAN 和 LAN 就能当主路由用：LAN 设备自动拿到 IP，所有设备默认直连，面板里加好节点和规则就按设备分流。
2. 环境刷完就是锁好的：内核模块、防火墙区域、IP 转发、关闭流量卸载、IPv6 策略、服务自启，全部由镜像在首次开机时配好，用户不需要像现在的主机检查那样逐条修复。
3. 面板里一个开关把这台机器切到旁路由，切错了会自动回滚，不会把自己锁在外面。
4. 升级：面板里一键升级 Switchyard（不用刷固件）；刷新固件时保留配置和数据。
5. SSH / 串口 / failsafe 始终可用；Switchyard 自己出问题时，一条命令或刷回出厂都能让局域网恢复上网。

暂不做：在面板里配置 WAN / Wi-Fi、IPv6 透明接管（第一期在 LAN 上关掉 IPv6）、MIPS / ARMv7 机型、自建软件源。

## 2. 总体结构

```mermaid
flowchart LR
  subgraph FW[固件 = OpenWrt + Switchyard]
    subgraph OW[OpenWrt 自带]
      netifd[netifd\nWAN: DHCP/PPPoE]
      fw4[fw4 防火墙\nlan / wan / switchyard 区域]
      dnsmasq[dnsmasq\nDHCP + 本地域名 :53]
      dropbear[dropbear SSH]
      luci[LuCI]
    end
    subgraph SY[Switchyard]
      procd[/etc/init.d/switchyard\nprocd 守护/] --> sy[switchyard 面板 :8880]
      sy --> sb[sing-box\ntun sy-tun0 + auto_redirect]
      sy --> guard[nft 表 switchyard_guard\n断网保护]
      sy -- uci / ubus --> netifd
    end
  end
  LAN[局域网设备] -- 网关/DNS = 路由器 --> fw4
  fw4 -- 转发流量 --> sb
  sb -- 直连 / 节点 --> netifd --> WAN((上游 / 光猫))
  sb -- 本地域名 .lan --> dnsmasq
```

## 3. 平台识别（一套代码的关键）

新增 `internal/platform`：

```go
type Kind string // "generic" | "openwrt"

type Info struct {
    Kind    Kind
    Release string // DISTRIB_RELEASE，例如 "24.10.4"
    PkgMgr  string // "opkg" | "apk"
}

func Detect(read func(string) ([]byte, error)) Info
```

- 读 `/etc/openwrt_release`，没有就是 `generic`。
- 环境变量 `SWITCHYARD_PLATFORM=generic|openwrt` 强制指定，用于测试和在普通 Linux 上模拟。
- `hostEnv`（`internal/api/gateway_host.go`）加一个 `platform platform.Info` 字段，测试里照样可以伪造。

平台不同的地方都通过 `Info.Kind` 分支，并且**只在宿主机适配层分支**（主机检查、网卡识别、首次默认值、升级方式、init 系统）。编译器（`internal/compiler`）只多一个输入参数，不读文件、不判断平台。

| 地方 | generic（现状，不变） | openwrt |
|---|---|---|
| 首次启动默认值 | `GatewaySettings.Enabled=false` | 透明接管默认打开，角色 = 主路由，见第 5 节 |
| LAN 网卡 | 默认路由所在网卡（`defaultRouteIface`） | uci / ubus 里的 `lan` 接口（通常是 `br-lan`） |
| DNS 兜底 | `DNSFallback` 在 `<旁路由 IP>:53` 起 direct 入站 | 不起（53 端口归 dnsmasq，sing-box 停了 dnsmasq 本身就是兜底） |
| 主机检查 | ufw / firewalld / Docker / sysctl 那一套 | fw4 区域、流量卸载、odhcpd IPv6、dnsmasq，见第 7 节 |
| 运行用户 | systemd 下的 `switchyard` 用户 + capabilities | root（procd），见第 9 节 |
| 升级 | `switchyard-upgrade.path` + `install.sh` | 面板直接替换 overlay 里的二进制，见第 10 节 |

## 4. 镜像构建

### 4.1 用 ImageBuilder，不做 OpenWrt 软件包

第一期**不写 OpenWrt 的 ipk / apk 包**，原因：

- OpenWrt 24.10 用 opkg（ipk），25.x 起换成 apk v3（ADB 格式），两套包都要维护；
- 我们本来就有按架构打好、带 sha256 的 release 压缩包（`make release`），里面就是 `switchyard` 和 `sing-box` 两个静态二进制；
- ImageBuilder 的 `FILES=` 可以把任意文件放进 rootfs，正好满足「刷完就锁好」。

以后要进软件源（让已经装好 OpenWrt 的用户 `opkg install`）再补包，届时复用第 4.2 节的同一组文件。

### 4.2 镜像里的文件（新目录 `openwrt/files/`）

| 路径 | 说明 |
|---|---|
| `/usr/lib/switchyard/switchyard`、`/usr/lib/switchyard/sing-box` | 出厂版本的二进制，在只读的 squashfs 里，「恢复出厂」= 回到这个版本 |
| `/etc/init.d/switchyard` | procd 启动脚本（第 9 节） |
| `/etc/config/switchyard` | uci 配置：面板端口、监听地址、订阅端口、数据目录。**只放启动参数**，业务数据仍在 SQLite |
| `/etc/uci-defaults/90-switchyard` | 首次开机执行一次，把环境锁好（第 4.4 节） |
| `/lib/upgrade/keep.d/switchyard` | 刷固件时保留：`/etc/config/switchyard`、`/etc/switchyard/` |
| `/usr/share/rpcd/acl.d/`、`/usr/lib/lua/luci/…` | 可选：LuCI 里加一个「Switchyard」菜单，只跳转到面板 |

### 4.3 预装的 OpenWrt 软件包

`PACKAGES=` 里加：`kmod-tun kmod-nft-tproxy kmod-nft-socket nftables ip-full ca-bundle`。可选 `luci luci-app-ttyd`（网页终端）。用 `-dnsmasq dnsmasq-full` 换掉精简版 dnsmasq：要用 `nftset` 和更完整的转发选项，第一期不是必须，先列在这里。

### 4.4 首次开机脚本 `90-switchyard`（环境锁好）

全部用 `uci` 修改，脚本可以重复执行（已存在就跳过）：

1. **防火墙区域**：新增 zone `switchyard`（`device sy-tun0`，input / output / forward 都 ACCEPT），新增 forwarding `lan → switchyard`、`switchyard → lan`。这对应现在 `install.sh --gateway` 往 FORWARD 链里加的放行规则，但写进 fw4，重启防火墙也不会丢。
2. **关闭流量卸载**：`firewall.@defaults[0].flow_offloading=0`、`flow_offloading_hw=0`。卸载后已建立的连接会绕过 nft 链，和 auto_redirect 冲突。
3. **IPv6**：第一期只接管 IPv4，所以在 LAN 上关掉 IPv6 下发：`dhcp.lan.ra=disabled`、`dhcp.lan.dhcpv6=disabled`、删除 `network.globals.ula_prefix`。WAN 侧 IPv6 保留（路由器本身仍可用 IPv6 访问上游）。同时把 `DNSIPv4Only` 默认值设为 true。
4. **dnsmasq**：保持监听 53、负责 DHCP 和 `.lan` 本地域名，不改端口。
5. **IP 转发**：OpenWrt 默认已开，脚本只做检查。
6. **管理口只对 LAN 开放**：fw4 的 wan zone 默认 `input REJECT`，8880 / 8881 / 1080 都不会暴露到 WAN，不额外加规则。需要从外网拉订阅的用户在面板里打开「订阅端口对外开放」（第二期，写一条 fw4 redirect / rule）。
7. `/etc/init.d/switchyard enable`。

### 4.5 构建脚本

新增 `scripts/build-openwrt.sh` 和 Makefile 目标 `make openwrt ARCH=amd64|arm64 OPENWRT=24.10.x`：

1. `make release` 产出 `dist/switchyard-<ver>-linux-<arch>.tar.gz`（已有）；
2. 下载对应版本、对应 target 的 ImageBuilder（x86/64、armsr/armv8 通用 ARM64 EFI，以及 rockchip/armv8 这类具体板子），校验 sha256；
3. 解包 release 到 `openwrt/files/usr/lib/switchyard/`；
4. `make image PROFILE=… PACKAGES="…" FILES=openwrt/files`；
5. 产物：`switchyard-openwrt-<ver>-x86-64-generic-ext4-combined-efi.img.gz`、`…-squashfs-…` 等，连同 sha256 发到 release。

固件版本号 = `<OpenWrt 版本>-sy<Switchyard 版本>`，例如 `24.10.4-sy<Switchyard 版本>`。

## 5. 首次启动默认值

`internal/store` 第一次建库时调用 `model.DefaultSettings()`。改为 `model.DefaultSettingsFor(platform.Info)`，OpenWrt 上与现在的差别只有：

| 字段 | generic | openwrt |
|---|---|---|
| `Gateway.Enabled` | false | **true** |
| `Gateway.DNSIPv4Only` | false | true |
| `Gateway.UnknownPolicy` / `UnknownOutbound` | allow / direct | 不变：allow / direct |
| `Router.Role`（新） | 不适用 | `main` |

未知设备默认直连，所以「默认打开接管」不会改变任何设备的上网结果：没加节点之前整网都是直连，只是流量已经经过 sing-box，面板里能看到设备、网速，规则一加就生效。

**只影响新库**。已有数据库（比如从普通 Linux 导出的备份恢复到固件上）不改 `Gateway.Enabled`；恢复时「保留本机网络设置」的逻辑同样适用于新增的 `Router` 字段（`internal/backup`）。

## 6. 主路由模式：透明接管要改的地方

现在的透明接管是按旁路由写的：一个网口、靠默认路由找 LAN、只拦从 LAN 转发出去的流量。当主路由时要改以下几处。

### 6.1 LAN 识别

**问题**：`detectLAN`（`gateway_host.go:136`）在 `LANInterface` 为空时取默认路由所在的网卡。主路由上默认路由在 **WAN**，会把 WAN 网段当成 LAN；如果光猫后面是 `192.168.0.0/24` 这类私网地址，还会通过 `lanSettled` 检查，结果错误地生效。

**改法**：OpenWrt 上新增 `openwrtLAN()`：

1. `ubus call network.interface.lan status` 取 `l3_device`（如 `br-lan`）和 `ipv4-address`；
2. ubus 不可用时退回 `uci get network.lan.device`，再从内核读这块网卡的地址；
3. 结果直接视为已确认（`lanSettled=true`），不再看默认路由。

用户在面板里手动填的 `LANInterface` / `LANCIDRs` 优先级不变。多 LAN（比如 `guest` 接口）第一期不自动识别，手动加 `LANCIDRs` 即可。

### 6.2 DNS

主路由上 LAN 设备的 DNS 是 DHCP 下发的路由器地址，dnsmasq 在 53 端口应答。透明接管打开时，sing-box 的 auto_redirect 会把 LAN 发往 53 端口的查询转给自己（`hijack-dns`，`gateway.go:81`）。这样 dnsmasq 负责的 `.lan` 本地域名和 DHCP 主机名就解析不到了。

**改法**：

- 编译器新增输入 `Input.Gateway.LocalDNS`（OpenWrt 上为 `127.0.0.1:53`，generic 为空）。不为空时，在 DNS 规则最前面加一条：`domain_suffix` = uci 的 `dhcp.@dnsmasq[0].domain`（默认 `lan`），再加 LAN 网段对应的反向解析区（`*.168.192.in-addr.arpa` 等），交给 `dns-local`（`udp://127.0.0.1:53`）。设备规则、断网保护都不受影响。
- 不再生成 `DNSFallback` 入站（`compile.go:491`）：53 端口被 dnsmasq 占着，而且 sing-box 停止时设备的 DNS 直接落到 dnsmasq，本来就是兜底。
- dnsmasq 自己的上游仍是 WAN 下发的 DNS。dnsmasq 是路由器本机进程，tun 里的 `ExcludeUIDRange` 已经把本机流量排除，不会被接管。

**需真机验证**：sing-box 1.14 的 auto_redirect 在 prerouting 里对发往本机 53 端口的处理方式；如果它不拦截发往路由器自己的 DNS，就改成让 dnsmasq `server=` 转发给 sing-box 的 DNS 入站（HomeProxy 的做法），本地域名仍由 dnsmasq 应答。两种做法对外表现一样，实现前先在 QEMU 里确认。

### 6.3 只接管 LAN 发起的流量

主路由上还有**从 WAN 进来的流量**：端口转发（DNAT 到内网服务器）、UPnP。这类连接的回包从 LAN 发出，如果被 tun 的策略路由接管，会被送进代理，连接就断了。

**改法**（按顺序尝试，需真机验证）：

1. tun 入站加 `include_interface: ["br-lan"]`（只接管从 LAN 网卡进来的流量）；
2. 在我们自己的 nft 表里给 `ct status dnat` 且 `ct direction reply` 的包打 sing-box 认的绕过标记，让 WAN 发起的连接整条不进 tun；
3. e2e 里加一个用例：WAN 侧访问端口转发到 LAN 的 HTTP 服务，透明接管打开时必须正常。

### 6.4 断网保护

`internal/guard` 的规则（只拦「来自 LAN 网段、目的地是公网、没经过 `sy-tun0`」的**转发**流量）当主路由时语义不变，只要 LAN 网段来自 6.1 节。优先级 `-5` 早于 fw4 的 forward（`0`），不冲突。

**主路由上的影响比旁路由大**：sing-box 挂了，旁路由场景下用户可以把设备网关改回主路由；主路由场景下整个家断网。需要用户决定（见第 12 节）：

- 方案 A（推荐）：固件里默认**开**断网保护，同时 procd 自动拉起（`respawn`），并且 `switchyard rescue` 一条命令关掉；
- 方案 B：固件里默认**关**，宁可短时间直连也不断网。

### 6.5 设备识别

主路由本身就是 DHCP 服务器，`/tmp/dhcp.leases` 里 IP、MAC、主机名都是准的（`leaseHostnames` 已经在读这个文件，`gateway_host.go:712`）。第一期只用它补全「发现的设备」的主机名；第二期考虑「按 MAC 登记设备时，自动在 dnsmasq 里做 IP 静态分配」（`uci add dhcp host`），这样按 IP 识别就不会因为 IP 变化失效。

## 7. 主机检查（OpenWrt 版）

`preflight` 在 OpenWrt 上换一组检查项，ID 保持稳定，供前端使用：

| ID | 新 / 改 | 检查 | 失败级别 |
|---|---|---|---|
| `os`、`cap_net_admin`、`tun_device`、`singbox` | 不变 | 同现在 | fail |
| `ip_forward` | 不变 | 同现在 | fail |
| `lan` | 改 | 用 6.1 节的 ubus 结果 | fail |
| `fw4_zone` | 新 | uci 里有 `switchyard` zone 且包含 `sy-tun0`，并有 `lan ↔ switchyard` 转发 | fail，修复按钮 = 重跑 `90-switchyard` |
| `flow_offload` | 新 | `flow_offloading` / `flow_offloading_hw` 为 0 | warn |
| `lan_ipv6` | 替代 `ipv6_leak` | `dhcp.lan.ra` / `dhcpv6` 关闭 | warn |
| `dnsmasq` | 新 | dnsmasq 在运行并监听 53 | warn |
| `forward_policy`、`input_policy` | 不跑 | fw4 由 `fw4_zone` 覆盖；现在的 iptables / ufw 解析不适用 | — |

修复提示里的命令全部换成 `uci set …; uci commit; /etc/init.d/firewall reload` 这类写法，不再提 ufw / Docker / sysctl.d。

## 8. 旁路由模式（手动切换）

### 8.1 数据模型

新增 `model.RouterSettings`（只在 OpenWrt 上出现，generic 下 API 不返回）：

```go
type RouterRole string // "main" | "side"

type RouterSettings struct {
    Role RouterRole `json:"role"`
    // 旁路由参数（Role=side 时必填）
    SideIP      string `json:"sideIp"`      // 本机在主路由网段里的地址，如 192.168.1.5/24
    SideGateway string `json:"sideGateway"` // 主路由地址，如 192.168.1.1
    SideDNS     string `json:"sideDns"`     // 默认 = SideGateway
}
```

接口：`GET /api/router`、`POST /api/router/role`（发起切换）、`POST /api/router/confirm`（确认切换）。不能通过 `PUT /api/settings` 修改，和 `Gateway` 一样。

### 8.2 切换过程（带自动回滚）

切换会改网络配置，最怕的是改完连不上面板也连不上 SSH。照 LuCI 的「应用并在 90 秒内确认」做：

1. 面板填旁路由参数，提交前先在页面上给出新地址：「切换后请访问 `http://192.168.1.5:8880`，90 秒内不确认会自动恢复」；
2. 后端把 `/etc/config/network`、`/etc/config/dhcp`、`/etc/config/firewall` 复制到 `/etc/switchyard/rollback/`；
3. 用 uci 改配置：
   - `network.lan`：`proto=static`、`ipaddr=SideIP`、`gateway=SideGateway`、`dns=SideDNS`；
   - `dhcp.lan.ignore=1`（关掉本机 DHCP，避免和主路由抢）；
   - `network.wan` / `wan6`：`disabled=1`（旁路由不用 WAN 口；网口可以在 LuCI 里再并进 br-lan）；
4. 启动一个**独立于 switchyard 进程**的回滚计时器（`/usr/libexec/switchyard/rollback.sh`，由 procd 以单独实例启动，sleep 90 秒后恢复备份并 `reload_config`）。即使 switchyard 在切换过程中重启，回滚照样执行；
5. `reload_config`（netifd 和 dnsmasq 重新加载）；
6. 用户用新地址打开面板，点「确认」→ 停止回滚计时器，删除备份，写入 `Router.Role=side`；
7. 切回主路由走同样的流程，方向相反。

### 8.3 切换后 Switchyard 自己要做的

- `Role=side` 时 LAN 识别仍用 `lan` 接口（这时它就是唯一的网口），DNS 规则仍转发 `.lan`（dnsmasq 还在，只是不发 DHCP）；
- 断网保护、未知设备策略、设备规则都不用改，这就是现在的旁路由；
- 面板「旁路由」页顶部显示角色和切换按钮，把现在 README 里「让设备走旁路由」那一节放进页面说明。

## 9. 进程管理：procd 启动脚本

```sh
#!/bin/sh /etc/rc.common
START=95
USE_PROCD=1

start_service() {
    config_load switchyard
    local port listen sub_port data
    config_get port      main port      8880
    config_get listen    main listen    0.0.0.0
    config_get sub_port  main sub_port  8881
    config_get data      main data      /etc/switchyard

    local bin=/usr/lib/switchyard/switchyard
    [ -x /opt/switchyard/switchyard ] && bin=/opt/switchyard/switchyard   # 面板升级过的版本

    procd_open_instance
    procd_set_param command "$bin" -listen "$listen:$port" -sub-listen "$listen:$sub_port" \
        -data "$data" -sing-box "$(dirname "$bin")/sing-box"
    procd_set_param env SWITCHYARD_PLATFORM=openwrt
    procd_set_param respawn 3600 5 0     # 无限次自动拉起
    procd_set_param stdout 1
    procd_set_param stderr 1             # 日志进 logread
    procd_close_instance
}
```

- **以 root 运行**：OpenWrt 上要改 uci、写 `/etc`、替换自身二进制、调 ubus，而且系统里没有 systemd 那套加固，本来只有 root 一个用户。管理口只对 LAN 开放（4.4 节第 6 条）。`dropToOwner`（`privdrop_unix.go`）在数据目录属主是 root 时本来就不降权，不需要改。
- **数据目录** `/etc/switchyard`：在 overlay 上，刷固件时通过 keep.d 保留，也会进 LuCI 的「备份配置」。写入频率：流量每 10 分钟落盘一次（`trafficFlushEvery`），对 SSD / eMMC 没问题；待处理请求（`internal/reqlog` → 主数据库）每 30 秒写一次；实现前先在真机上统计一天的实际写入量，偏大时 OpenWrt 上把刷新间隔调长。
- **sing-box 工作目录**（规则集缓存、`cache.db`）放 `/etc/switchyard/sing-box/`，和现在一样。

## 10. 升级

### 10.1 面板一键升级（只升级 Switchyard，不刷固件）

`internal/upgrade` 新增 `ModeOpenWrt`：

1. 下载 `switchyard-<ver>-linux-<arch>.tar.gz` 并按现有流程校验 sha256；
2. 解压到 `/opt/switchyard.new/`，`switchyard -version` 自检；
3. 把当前 `/opt/switchyard/` 改名成 `/opt/switchyard.prev/`（第一次升级时没有，回滚目标就是 ROM 里的出厂版本），新目录改名成 `/opt/switchyard/`；
4. 写升级前的数据库快照（复用现有回滚逻辑），然后 `/etc/init.d/switchyard restart`；
5. 新版本 60 秒内没起来 → 由一个单独的 procd 实例（和 8.2 节的回滚计时器是同一套机制）换回 `.prev` 和数据库快照。

因为以 root 运行，不需要 `switchyard-upgrade.path` 这种借 systemd 提权的辅助服务。

### 10.2 刷新固件

用 OpenWrt 自带的 sysupgrade（LuCI「备份 / 升级」页面）。`/etc/switchyard`、`/etc/config/*` 通过 keep.d 保留；`/opt/switchyard`（面板升级过的版本）**不保留**，刷完使用新固件自带的版本，正好是期望的行为。数据库版本比新固件里的 Switchyard 还新时（降级刷机），启动失败要在 `logread` 里给出明确提示，复用现有「新版本导出的备份不能恢复到旧版本」的检查。

## 11. 终端与恢复

- **SSH**：dropbear 默认开启，只对 LAN 开放（fw4 wan input REJECT）。`switchyard setup-link`、`switchyard admin-password`、`switchyard backup/restore` 都照常可用，不需要 sudo。
- **串口 / VGA 控制台**：x86 和大多数 ARM 板都有，OpenWrt 默认在上面开 shell。
- **网页终端**（可选）：镜像里预装 `luci-app-ttyd`。
- **新增 `switchyard rescue`**：一条命令恢复上网，给 SSH / 串口用：
  1. `nft delete table inet switchyard_guard`（断网保护）；
  2. `nft delete table inet sing-box`（sing-box 遗留的接管规则）；
  3. 把 `Gateway.Enabled=false` 写进数据库，下次启动不再接管；
  4. 打印当前角色、LAN 地址，以及重新打开接管的方法。
- **failsafe**：OpenWrt 开机时按复位键进入 failsafe，此时不运行任何服务，可以 `firstboot` 恢复出厂。Switchyard 不需要额外处理。
- 断网保护只作用于 forward 链，从不影响 input / output：SSH、面板、LuCI 在任何情况下都能从 LAN 访问。这一点在 e2e 里固定测试。

### 11.1 首次设置（没有屏幕）

现在的设置链接打印在终端里，路由器上看不到。按 OpenWrt 自己的做法（首次开机 root 没有密码，LAN 上谁都能进 LuCI）设计：

- 还没有管理员账号时，**来自 LAN 网段**的请求打开 `http://<路由器>:8880/setup` 不需要 token；WAN 来源一律拒绝（本来也被 fw4 挡住了）；
- 设置页同时要求设置 **root 密码**（调用 `passwd`），这样 SSH 和 LuCI 也一起锁上；
- token 方式继续保留（`switchyard setup-link`，`logread | grep setup` 也能看到）。

## 12. 需要你决定的事

| # | 问题 | 建议 |
|---|---|---|
| 1 | 主路由下断网保护默认开还是关（6.4） | 开，配合 procd 自动拉起和 `switchyard rescue` |
| 2 | 首次设置在 LAN 上是否免 token（11.1） | 免 token，但同时强制设置 root 密码 |
| 3 | LAN 上的 IPv6 第一期直接关（4.4 第 3 条） | 关。IPv6 透明接管放到后面单独做 |
| 4 | 首批硬件 target | x86_64 + armsr/armv8，再挑一两块常见 rockchip 板子 |
| 5 | 基于哪个 OpenWrt 版本 | 实现时最新的稳定版；只支持一个大版本，不同时维护 opkg 和 apk |
| 6 | 默认 LAN 地址 | 保持 OpenWrt 默认的 `192.168.1.1`，构建时可改。主路由接在光猫后面时，光猫常用 `192.168.1.x`，可以考虑换成 `192.168.50.1` |

## 13. 改动清单

| 模块 | 文件 | 改动 |
|---|---|---|
| 平台识别 | `internal/platform/`（新） | `Detect`，环境变量覆盖，单元测试 |
| 启动 | `cmd/switchyard/main.go` | 识别平台，传给 store / api；新增 `rescue` 子命令（新文件 `rescue.go`） |
| 模型 | `internal/model/model.go` | `RouterSettings`、`DefaultSettingsFor(platform)`、新增主机检查 ID |
| 存储 | `internal/store` | 新库按平台默认值建库；`Router` 字段读写 |
| 备份 | `internal/backup` | 「保留本机网络设置」包含 `Router` |
| LAN 识别 / 主机检查 | `internal/api/gateway_host.go` | `openwrtLAN()`（ubus / uci）；OpenWrt 检查项 |
| 透明接管 | `internal/api/gateway.go`、`gateway_watch.go` | OpenWrt 上不设 `DNSFallback`；传 `LocalDNS` |
| 编译器 | `internal/compiler/gateway.go`、`compile.go` | `LocalDNS` 规则；`include_interface`；golden 测试 |
| 角色切换 | `internal/api/router.go`（新）、`internal/openwrt/`（新：uci 读写、备份、回滚计时器） | 8.2 节流程 |
| 升级 | `internal/upgrade/upgrade.go` | `ModeOpenWrt` |
| 待处理请求 | `internal/api/requests.go` | 视写入量统计结果，OpenWrt 上调长 `requestFlushEvery` |
| 前端 | `web/src/views/GatewayView.vue`、`components/gateway/*`、`api/gateway.ts` | 角色显示与切换、确认倒计时页、OpenWrt 检查项与修复提示；generic 下不显示 |
| 首次设置 | `internal/api/auth.go`、设置页 | LAN 免 token、设置 root 密码（仅 OpenWrt） |
| 镜像 | `openwrt/files/**`（新）、`scripts/build-openwrt.sh`（新）、`Makefile` | 第 4 节 |
| 测试 | `scripts/e2e-openwrt.sh`（新） | 第 14 节 |
| 文档 | `README.md`、`docs/API.md` | 固件版安装、角色切换 API、rescue |

普通 Linux / Docker 路径上没有任何行为变化：所有新逻辑都由 `platform.Kind == openwrt` 打开，单元测试里每一项都覆盖 generic 不变。

## 14. 测试

1. **单元测试**（任何系统上都能跑）：`hostEnv` 伪造 `/etc/openwrt_release`、ubus 输出、uci 输出；覆盖 LAN 识别（尤其是「WAN 是私网地址」那种情况）、主机检查、默认值、编译器 golden（带 / 不带 `LocalDNS`）。
2. **e2e（QEMU x86_64）**：`scripts/e2e-openwrt.sh` 启动构建出来的 combined 镜像，两块虚拟网卡（WAN 接一个模拟上游 + 节点，LAN 接一个客户端 namespace）。用例：
   - 开机后客户端 DHCP 拿到地址、能直连上网；
   - 加节点和设备规则后按规则分流，DNS 经节点解析；
   - `router.lan` 和 DHCP 主机名能解析；
   - WAN → 端口转发 → LAN 服务正常（6.3 节）；
   - `kill -9 sing-box`：开断网保护时 LAN 不能上公网，但 SSH 和面板能访问；procd 拉起后自动恢复；
   - `switchyard rescue` 后立即恢复直连；
   - 切到旁路由、不确认 → 90 秒后自动回到主路由；确认 → 保持旁路由；
   - 面板升级成功；以及故意装一个起不来的版本，确认自动回滚；
   - sysupgrade 到新固件后数据保留。
3. **真机验收**：x86 软路由一台、R4S 或同类 ARM64 板子一台，PPPoE 拨号环境各跑一遍。

## 15. 分期

| 期 | 内容 | 粗估 |
|---|---|---|
| 1 | 平台识别、首次开机脚本、procd、ImageBuilder 构建、默认值、OpenWrt 主机检查、`rescue`、首次设置 | 1–2 周 |
| 2 | 主路由适配：LAN 识别、DNS 与 dnsmasq 共存、只接管 LAN 发起的流量、QEMU e2e | 2–3 周 |
| 3 | 旁路由切换（带回滚）、面板升级 `ModeOpenWrt`、前端、文档、真机验收 | 1–2 周 |
| 以后 | IPv6 透明接管、面板里配 WAN、DHCP 静态分配联动、OpenWrt 软件包 / 软件源、更多机型 | — |

第 2 期里 6.2、6.3 两处标了「需真机验证」：建议第 1 期一结束就先在 QEMU 里把这两点验证掉，再定第 2 期的具体做法。
