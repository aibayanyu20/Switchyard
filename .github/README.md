# Switchyard

Switchyard 是一个自托管的**按设备分流的代理路由器**。

- 你维护一组**节点**（上游代理：VLESS / VMess / Trojan / Shadowsocks / Hysteria2 / TUIC / SOCKS / HTTP / AnyTLS，可粘贴分享链接、订阅内容、Clash YAML 或 sing-box JSON 导入）；
- 每台**设备**（虚拟机、笔记本、容器、CI runner…）有自己的 SOCKS5 / HTTP 用户名和密码、一份**有序规则列表**和一个**默认出口**；
- 控制面（Go）把所有节点和设备编译成**一份** sing-box 配置，作为子进程运行 sing-box；每次修改都会先 `sing-box check`，失败不影响正在运行的配置，并保留最近 50 个配置版本；
- 旁路由模式（设备上不用装任何东西）、中转机、订阅与用量、实时网速、备份与迁移、面板一键升级。

所有设备共用一个 sing-box `mixed` 入站（同一端口同时支持 SOCKS5 和 HTTP 代理），按用户名区分设备。

> 这里是 GitHub 镜像，安装包、Docker 镜像和面板升级都走本仓库的 [Releases](https://github.com/aibayanyu20/Switchyard/releases) 和 `ghcr.io`。完整的功能说明见 [README.md](../README.md)，其中的安装 / 升级命令指向主仓库（Gitea），从 GitHub 安装请用本页的命令。

## 安装

### 一键安装（Linux + systemd，amd64 / arm64）

```bash
curl -fsSL https://github.com/aibayanyu20/Switchyard/releases/latest/download/install.sh | sudo bash
```

装完终端里会显示一个设置链接，用浏览器打开，自己设置用户名和密码就能用。

- 链接丢了 / 过期了：`sudo switchyard setup-link`
- 忘记密码：`sudo switchyard admin-password`
- 指定版本：`… | sudo bash -s -- --version v0.35.2`
- 旁路由模式：`… | sudo bash -s -- --gateway`
- 所有选项：`… | sudo bash -s -- --help`（选项说明见 [README.md](../README.md#安装)）

脚本会从本仓库的 Releases 下载对应架构的安装包并校验 sha256，安装 `switchyard` 和 `sing-box` 到 `/opt/switchyard`，数据放在 `/var/lib/switchyard`，并注册 systemd 服务 `switchyard`。

### Docker

每个正式版本都会推送多架构镜像（amd64 / arm64）：

```
ghcr.io/aibayanyu20/switchyard:<版本>    # 以及 <主.次>、latest
```

把 `docker-compose.yml` 里的 `image:` 换成它并删掉 `build:`，然后：

```bash
docker compose up -d
docker compose logs switchyard | grep setup     # 拿到首次设置链接
```

### 从源码构建

```bash
git clone https://github.com/aibayanyu20/Switchyard.git && cd Switchyard
make web && make build          # 需要 Go 和 pnpm
```

## 升级与卸载

```bash
# 升级到最新版（保留数据和账号）
curl -fsSL https://github.com/aibayanyu20/Switchyard/releases/latest/download/install.sh | sudo bash -s -- --upgrade
# 升级 / 回退到指定版本
curl -fsSL https://github.com/aibayanyu20/Switchyard/releases/latest/download/install.sh | sudo bash -s -- --upgrade --version v0.35.2

# 卸载（保留数据）
sudo bash /opt/switchyard/install.sh --uninstall
# 卸载并删除数据
sudo bash /opt/switchyard/install.sh --uninstall --purge
```

从 GitHub 安装的服务器，面板里的「检查版本 / 立即升级 / 自动升级」也查询本仓库的 Releases。Docker：`docker compose pull && docker compose up -d`。

## 发布（GitHub）

GitHub 和 Gitea 各跑各的工作流，互不影响：

- Gitea 只读 `.gitea/workflows/`（这个目录存在时会忽略 `.github/workflows/`），发布到 Gitea Release 和 `git.lingyu.org.cn` 镜像仓库；
- GitHub 只读 `.github/workflows/`，发布到本仓库的 Release 和 `ghcr.io`。

`.github/workflows/release.yml` 在推送 `v*.*.*` 标签时运行：先用 [`.github/scripts/use-github.sh`](scripts/use-github.sh) 把构建用的副本里的安装 / 升级地址换成 GitHub（仓库里的文件不变），再构建前端、`make release` 交叉编译 linux/amd64 + linux/arm64，创建 GitHub Release 并上传 `switchyard_<版本>_linux_<架构>.tar.gz`、`install.sh` 和 `checksums.txt`，最后推送 `ghcr.io` 多架构镜像。标签带 `-`（如 `v1.0.0-rc.1`）发布为预发布版本。不需要配置任何密钥。

```bash
git tag v1.2.3
git push origin v1.2.3     # Gitea 发布
git push github v1.2.3     # GitHub 发布
```

发布流程不跑测试：打标签前先在本地跑通 `make test` 和前端测试。`.github/workflows/ci.yml` 在推送到 `main` 和 PR 时运行 Go / 前端测试和 ShellCheck。

## API

HTTP API 见 [docs/API.md](../docs/API.md)。
