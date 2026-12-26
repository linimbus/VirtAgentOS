# VirtAgentOS — 智能虚拟化管理系统（Debian 13.8 Trixie）

> 基于 **Debian 13.8 (Trixie) + libvirt + QEMU/KVM + Go** 构建可安装、可运行、可验证的虚拟化管理平台。仓库仅保留 Debian 构建代码与脚本。

## 当前交付状态

| 验收项 | 状态 | 说明 |
|---|---|---|
| Debian 13.8 (Trixie) 构建 | ✅ 已实现并验证 | `debian/` + `scripts/debian-build.sh`/`debian-build-disk.sh`：`mmdebstrap` 构建最小化系统（Linux 6.12.117 LTS / systemd）+ `.deb` + APT 仓库 + BIOS/UEFI 双引导 live hybrid ISO + 持久化 qcow2（BIOS GRUB + UEFI ESP）；产物位于 `artifacts/debian/` |
| ISO 自定义分区与文件系统 | ✅ 已实现并验证 | `/usr/sbin/virtagent-install`：交互向导/非交互参数、MBR/GPT、BIOS/UEFI GRUB、独立 `/data` 分区、根分区 ext4/xfs/btrfs、数据分区 ext4/xfs/btrfs/vfat、可选 swap、已有分区复用；ISO 内置 `parted/sfdisk/fdisk/gdisk/sgdisk/lsblk/blkid/wipefs/mkfs.*` |
| 安装多网卡 IP/DHCP | ✅ 已实现并验证 | 安装器检测物理网卡，交互模式逐网卡询问 DHCP 或静态 IPv4/CIDR（可选网关/DNS）；非交互 `--net IFACE:dhcp\|none\|static,IP/CIDR[,GW[,DNS]]` 可重复；未指定默认 DHCP；Debian 目标写入 `systemd-networkd` 每网卡 `10-<iface>.network` |
| Web 文件管理（仅 `/data`） | ✅ 已实现并验证 | Web“文件管理”页面 + `/api/v1/files*`：目录浏览、多文件上传、下载、新建目录、重命名、递归删除、ISO 列表；根目录 `VIRTAGENT_FILE_ROOT` 默认 `/data`，拒绝绝对路径、`..` 穿越、反斜杠/NUL、符号链接与越界访问；上传原子落盘并写审计 |
| Web 创建 VM 首次从 ISO 启动 | ✅ 已实现并验证 | 创建表单可选择 `/data` 下 `.iso`（文件管理页 ISO 可一键“创建 VM”）；首次启动优先光驱引导，启动成功后自动切换持久定义为磁盘优先；支持 `POST /api/v1/vms/{id}/eject-iso` 与 CLI `vm eject-iso` |
| KVM 虚拟机生命周期 | ✅ 已实现并在 WSL 验证 | 创建/启动/停止/强制停止/重启/删除；配置持久化；崩溃/异常退出状态更新 |
| 镜像与存储 | ✅ 已实现并验证 | qcow2 导入（上传/本地路径）、列表、删除引用保护、SHA-256 + `qemu-img check` 校验、基于镜像创建增量盘、存储容量统计 |
| 网络与访问 | ✅ 已实现并验证 | 默认桥接 `va-br0`、tap 自动绑定、网桥创建/删除、VNC 后端仅回环、PNG 截图、串口日志 |
| VNC 实时控制台 | ✅ 已实现并验证 | 认证 WebSocket RFB 代理（`GET /api/v1/vms/{id}/vnc`）；Web 内嵌 RFB 3.8 客户端支持画面、键盘、鼠标、右键/滚轮、Ctrl+Alt+Del |
| VNC 开放链接（原生客户端） | ✅ 已实现并验证 | 每台 VM 独立端口（1024–65535，默认关闭、冲突回滚）；`virtagentd` 原生 RFB 代理提供无认证/VNC 密码认证（密钥 `0600`、API 不回显）与 VeNCrypt TLS（自签证书与 SHA-256 指纹） |
| 系统更新 | ✅ 已实现并验证 | Debian 默认使用 **apt**（trixie/updates/security + VirtAgentOS 本地 APT 仓库 + `unattended-upgrades`）；Web“系统更新”页与 `virtagent-update` zip 更新脚本仍保留 |
| 统一 CLI + REST API + Web 控制台 | ✅ 已实现并验证 | `virtagent` 人类可读/JSON；异步任务、审计、事件；Web 登录、虚拟机、VNC、文件管理（仅 `/data`）、镜像、网络、任务中心、系统更新、系统状态 |
| 认证与审计 | ✅ 已实现 | bcrypt 管理员 + HMAC 令牌/Cookie；操作审计 JSONL；事件流 |

> 详细验证记录见 [`docs/verification.md`](docs/verification.md)，Debian 构建与安装说明见 [`docs/debian.md`](docs/debian.md)。  
> 当前 WSL2 环境未开启嵌套虚拟化，`virtagentd` 自动回退 QEMU TCG 完成功能验证；在支持虚拟化的物理机/开启嵌套虚拟化的环境中自动启用 KVM。

## 仓库结构

```
/root/workspace/VirtAgentOS/
├── backend/                         # Go 管理服务、CLI 与内嵌 Web 控制台
│   ├── cmd/virtagentd/              # 管理守护进程
│   ├── cmd/virtagent/               # 统一 CLI
│   ├── cmd/virtagent-fetch/         # HTTPS 下载辅助（更新脚本使用）
│   ├── internal/api/                # REST 路由与认证中间件
│   ├── internal/service/            # VM/镜像/文件管理/网络/任务/认证/事件/健康/更新服务
│   ├── internal/vmhost/             # libvirt RPC 封装与域 XML 生成
│   ├── internal/agentclient/        # API 客户端（CLI 使用）
│   ├── internal/webui/dist/         # 原生 SPA（go:embed）
│   └── vendor/                      # 归档的 Go 依赖（离线构建）
├── debian/                          # Debian 13 rootfs 定制、isolinux/GRUB 配置、安装包脚本、APT 源
├── scripts/                         # Debian 构建、安装器、测试与部署脚本
│   ├── debian-build.sh              # 构建 Debian Live ISO / .deb / APT 仓库
│   ├── debian-build-disk.sh         # 构建持久化 qcow2 磁盘镜像
│   ├── virtagent-install            # Debian ISO 自定义分区/文件系统/多网卡安装器
│   ├── debian-iso-test.py           # Debian ISO 串口自动化验证（BIOS + UEFI）
│   ├── debian-disk-test.py          # 持久磁盘自动化验证（BIOS + UEFI + apt 持久化）
│   ├── install-test.py              # 自定义分区/文件系统/多网卡安装并回启验证
│   ├── verify-e2e.sh                # API/CLI 端到端验证
│   ├── web-ui-smoke.mjs             # Web 控制台无头浏览器验证
│   └── dev-deploy.sh                # WSL 开发部署
├── artifacts/                       # 构建产物与验证日志（debian/、bin/ 等）
├── docs/                            # 需求、架构、API、构建、Debian、验证文档
├── vendor/sources/                  # Go 工具链归档与 SHA-256
├── logs/                            # 构建/运行日志
└── Makefile
```

## 快速开始（WSL Ubuntu / Debian 主机）

```bash
cd /root/workspace/VirtAgentOS

# 1) 安装宿主机开发/构建依赖（首次；本环境已安装）
sudo bash scripts/setup-host.sh

# 2) 编译 Go 服务与 CLI，并启动 WSL 开发部署（systemd 托管 virtagentd）
make build-go
bash scripts/dev-deploy.sh

# 3) API/CLI 端到端验证（257 项：生命周期、VNC、VNC 开放链接、在线更新、Web 文件管理、ISO 首次启动等）
bash scripts/verify-e2e.sh

# 4) Debian 13.8 (Trixie) 构建与验证
bash scripts/debian-build.sh --clean          # 或 make debian-iso
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
bash scripts/debian-build-disk.sh --size-mb 3072
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2

# 自定义分区/文件系统 + 多网卡 DHCP/静态 IP 安装并回启验证
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G

# 5) Web 控制台无头验证（Windows Node + Edge；需先启动 dev-deploy 与测试更新源，详见 docs/verification.md）
"/mnt/c/Program Files/nodejs/node.exe" scripts/web-ui-smoke.mjs
```

默认账号：控制台 `root / virtagent`；Web/API `admin / virtagent123`（请通过 `/etc/virtagentos/virtagentos.conf` 中 `VIRTAGENT_ADMIN_PASSWORD` 修改）。

## 产物与最新验证结果

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` | 419,430,400 字节 | `11e24b969ba2c0689fd0e43ef59cf1fdb326f9ddd07e67bcd51ca01fe33461cb` |
| `artifacts/debian/virtagentos_0.1.0_amd64.deb` | 5,282,912 字节 | `6f0da3da57e430a9327f07d80bcfcc37e6dcf2078ab5f892f385ba6638af58f5` |
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` | 396,536,320 字节 | `c5ee0bcbe9a6a4dbcfa44b627731702d8ab5b6faf29744a99f593013c57dbb50` |

- E2E **257/257**、Web UI **52/52**
- Debian ISO **28/28**、持久磁盘 **26/26**
- 自定义安装 BIOS 多网卡 **21/21**、UEFI btrfs+vfat **15/15**（Debian 安装器变更后已重新构建并验证）
- Go 单元测试与 `go vet` 通过

## 文档

- [需求基线](docs/requirements.md)
- [架构设计](docs/architecture.md)
- [REST API 与 CLI 参考](docs/api.md)
- [构建、部署与安装指南](docs/build.md)
- [Debian 13.8 构建与 apt 更新](docs/debian.md)
- [验证记录](docs/verification.md)

## 安全提示

- 默认管理员密码为演示值，部署到网络前必须修改。
- 为简化 tap 网桥配置，libvirt 以 root 运行 QEMU guest（`/etc/libvirt/qemu.conf`）；后续可改为 `qemu` 用户 + 受控 `qemu-bridge-helper` / 预创建 tap 的最小权限方案。
- 管理服务默认监听 `0.0.0.0:8080`；部署到网络时请通过防火墙限制 `8080/tcp` 来源并修改默认管理员密码。
- 虚拟机 VNC 后端默认仅监听回环 `127.0.0.1`；外部访问统一经认证代理。外部“VNC 开放链接”默认关闭，请按需启用密码认证与 TLS，并核对 `SHA256:` 指纹。
- Web 文件管理硬性限制在 `/data` 内，拒绝 `..`、绝对路径与符号链接逃逸；上传的 ISO 也需置于 `/data` 后才能在创建虚拟机时选择。
- Debian 系统更新建议通过可信 HTTPS Debian 镜像/内部 APT 源进行（可后续为 Web 更新页增加 apt 模式）；`virtagent-update` zip 脚本默认校验 SHA-256 并在失败时自动回滚。
