<div align="center">

# Switchyard

**自托管的按设备分流代理路由器**

为局域网里的每一台设备单独指定规则和出口，统一编译为一份 sing-box 配置运行。

[![CI](https://github.com/aibayanyu20/Switchyard/actions/workflows/ci.yml/badge.svg)](https://github.com/aibayanyu20/Switchyard/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/aibayanyu20/Switchyard?sort=semver)](https://github.com/aibayanyu20/Switchyard/releases)
[![Go](https://img.shields.io/github/go-mod/go-version/aibayanyu20/Switchyard)](../go.mod)
[![Platform](https://img.shields.io/badge/platform-linux%20amd64%20%7C%20arm64-informational)](#系统要求)
[![License](https://img.shields.io/badge/license-%E4%BB%85%E9%99%90%E4%B8%AA%E4%BA%BA%E9%9D%9E%E5%95%86%E4%B8%9A%E4%BD%BF%E7%94%A8-red)](../LICENSE)

[快速开始](#快速开始) · [功能](#功能) · [使用手册](../README.md) · [API](../docs/API.md) · [Releases](https://github.com/aibayanyu20/Switchyard/releases)

</div>

> [!WARNING]
> 本项目**仅供个人学习与非商业用途的自用，禁止任何形式的商业使用**。本软件按“现状”提供，使用本软件产生的一切问题与后果（包括数据丢失、网络中断、账号封禁、经济损失或法律责任）均由使用者自行承担，作者概不负责。详见[许可与免责声明](#许可与免责声明)。

---

## 简介

Switchyard 是一个运行在家庭或办公网络中的代理控制面。你在网页面板中维护上游**节点**和接入的**设备**；每台设备拥有独立的认证凭据、有序规则列表和默认出口。Switchyard 把全部节点、设备和规则编译成**一份** [sing-box](https://github.com/SagerNet/sing-box) 配置并作为子进程运行，每次变更都先经过 `sing-box check` 校验，校验失败不会影响正在运行的配置。

设备可以通过两种方式接入，并可同时使用：

- **代理模式**：所有设备共用一个 `mixed` 入站（同一端口同时提供 SOCKS5 与 HTTP 代理），按用户名区分设备；
- **旁路由模式**：设备只需把网关和 DNS 指向 Switchyard 主机，即可被透明接管，适用于手机、电视、游戏机等无法设置代理的设备。

## 功能

| 类别 | 说明 |
|---|---|
| 节点管理 | 支持 VLESS、VMess、Trojan、Shadowsocks、Hysteria2、TUIC、SOCKS、HTTP、AnyTLS；可从分享链接、订阅、Clash YAML、sing-box JSON 导入；测速与备用节点 |
| 设备与规则 | 每台设备独立的凭据、规则和默认出口；设备规则 → 节点规则 → 全局规则 → 默认出口的分层匹配；规则方案、自定义分组、规则可视化编辑与代码模式 |
| 旁路由 | 基于 tun（`auto_route` + `auto_redirect`）透明接管；按来源 IP 或 MAC 识别设备；DNS 接管与防污染；断网保护、升级不断网、本地域名解析 |
| 自有服务器 | 通过 SSH 一键部署出口服务器与中转机；NAT 机器与端口区间；多级中转；服务器状态、延迟与流量监控 |
| 订阅分发 | 为订阅用户生成 Clash、sing-box、Shadowrocket 等客户端订阅；用量统计、配额与到期管理；外部订阅整合 |
| 可观测性 | 实时网速（WebSocket 推送）、连接与请求日志、流量额度提醒、配置拓扑图 |
| 运维 | 配置版本历史（保留最近 50 版）、加密备份与迁移、面板一键升级与自动升级、失败自动回滚 |

## 工作原理

```mermaid
flowchart LR
  subgraph LAN[局域网]
    A[设备 · 代理模式<br/>SOCKS5 / HTTP]
    B[设备 · 旁路由模式<br/>网关 + DNS]
  end
  subgraph SY[Switchyard 主机]
    P[控制面板<br/>Go + Vue]
    S[sing-box]
    P -- 编译 / 校验 / 下发配置 --> S
  end
  A --> S
  B --> S
  S --> N1[上游节点]
  S --> N2[自有服务器 / 中转机]
  S --> D[直连]
```

## 系统要求

| 部署方式 | 要求 |
|---|---|
| 一键安装 | Linux（systemd），amd64 或 arm64；root 权限 |
| Docker | Docker 与 Docker Compose，使用 host 网络 |
| 旁路由模式 | 仅 Linux；需要 `/dev/net/tun`、`CAP_NET_ADMIN` 与 IPv4 转发 |
| 源码构建 | Go 1.26+、Node.js 22 + pnpm；运行时需要 sing-box 1.12+（推荐 1.14.6） |

发布包已内置对应版本的 sing-box，无需单独安装。

## 快速开始

### 一键安装

```bash
curl -fsSL https://github.com/aibayanyu20/Switchyard/releases/latest/download/install.sh | sudo bash
```

安装完成后，终端会输出一次性的首次设置链接（24 小时内有效）。在浏览器中打开该链接，创建管理员账号即可开始使用。

常用选项：

| 选项 | 说明 |
|---|---|
| `--version vX.Y.Z` | 安装指定版本（默认最新正式版） |
| `--port N` | 管理面板端口（默认 `8880`） |
| `--gateway` | 同时完成旁路由模式所需的主机配置 |
| `--no-service` | 不注册 systemd 服务 |
| `--help` | 查看全部选项 |

参数写法：`curl -fsSL …/install.sh | sudo bash -s -- --port 9000`。

### Docker Compose

```bash
git clone https://github.com/aibayanyu20/Switchyard.git && cd Switchyard
docker compose up -d --build
docker compose logs switchyard | grep setup    # 获取首次设置链接
```

也可以直接使用预构建的多架构镜像 `ghcr.io/aibayanyu20/switchyard:<版本>`（另有 `<主.次>` 与 `latest` 标签）：将 `docker-compose.yml` 中的 `image:` 替换为该镜像并删除 `build:`。

### 从源码构建

```bash
make web                          # 构建前端并嵌入二进制
make build                        # 输出 bin/switchyard
./bin/switchyard -data ./data     # 启动后在终端获取首次设置链接
```

### 默认端口

| 端口 | 用途 |
|---|---|
| `8880` | 管理面板与 API |
| `8881` | 订阅链接（仅提供 `/sub/`，不暴露管理接口） |
| `1080` | 代理入站（SOCKS5 + HTTP），可在面板中修改 |

## 接入设备

在面板「设备」页新建设备后获得用户名和密码，以服务器 `192.168.10.2` 为例：

```bash
# SOCKS5（推荐 socks5h：域名在服务器端解析，域名规则可可靠命中）
curl -x socks5h://vm-01:<密码>@192.168.10.2:1080 https://ifconfig.me

# HTTP 代理（同一端口）
curl -x http://vm-01:<密码>@192.168.10.2:1080 https://ifconfig.me
```

旁路由模式下，将设备（或主路由 DHCP 下发）的**网关**和 **DNS** 设置为 Switchyard 主机的局域网 IP 即可，详见[使用手册](../README.md)。

## 升级与卸载

```bash
# 升级到最新版本（保留数据与账号）
curl -fsSL https://github.com/aibayanyu20/Switchyard/releases/latest/download/install.sh | sudo bash -s -- --upgrade

# 卸载（保留数据）；追加 --purge 同时删除数据
sudo bash /opt/switchyard/install.sh --uninstall
```

也可以在面板「系统设置 → 运行状态」中检查版本并一键升级，或开启每日自动升级。新版本启动失败时会自动回滚到原版本和升级前的数据库。

## 文档

- [使用手册](../README.md)：安装选项、备份与迁移、旁路由、中转机、订阅、规则语义等完整说明
- [HTTP API](../docs/API.md)
- [更新日志](https://github.com/aibayanyu20/Switchyard/releases)

## 开发

```bash
go run ./cmd/switchyard -data ./data    # 后端，监听 :8880
cd web && pnpm install && pnpm dev       # 前端，Vite 将 /api 代理到 :8880
```

```bash
make test                                # Go 测试
cd web && pnpm typecheck && pnpm test    # 前端类型检查与测试
```

未安装 sing-box 时程序仍可运行，配置会正常生成并记录为 `skipped`，但不会生效。

## 发布

版本发布由 GitHub Actions 自动完成：推送 `v*.*.*` 标签后，[release 工作流](workflows/release.yml)会交叉编译 linux/amd64 与 linux/arm64，创建 GitHub Release（安装包、`install.sh`、`checksums.txt`），并推送多架构镜像到 `ghcr.io`。带 `-` 的标签（如 `v1.0.0-rc.1`）发布为预发布版本。

```bash
git checkout github-main && git merge main
git push github
git push github github-main:refs/tags/v1.2.3
```

发布标签必须指向 `github-main` 分支上的提交。

## 许可与免责声明

Copyright (c) 2026 aibayanyu20. 保留所有权利。

- **仅限个人非商业使用**：本项目仅供个人学习、研究和非商业目的的自用。
- **禁止商用**：未经作者书面许可，不得将本项目全部或部分用于任何商业用途，包括出售、出租或转授权，以本项目提供收费服务（代理、订阅、托管等），集成到商业产品或服务中，以及在营利性组织内部使用。
- **合法使用**：使用者须遵守所在国家或地区的法律法规，不得用于任何违法用途。
- **免责**：本项目按“现状”提供，不附带任何形式的保证。因使用、无法使用或误用本项目引起的任何直接或间接损失，作者概不负责。

下载、安装或以任何方式使用本项目，即表示你已阅读并同意上述条款。完整条款见 [LICENSE](../LICENSE)。
