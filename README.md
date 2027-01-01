# VirtAgentOS — 智能虚拟化管理系统（Debian 13.8 Trixie）

> 基于 **Debian 13.8 (Trixie) + libvirt + QEMU/KVM + Go** 构建可安装、可运行、可验证的虚拟化管理平台。仓库仅保留 Debian 构建代码与脚本。

## 当前交付状态

| 验收项 | 状态 | 说明 |
|---|---|---|
| Debian 13.8 (Trixie) 构建 | ✅ 已实现并验证 | `debian/` + `scripts/debian-build.sh`/`debian-build-disk.sh`：`mmdebstrap` 构建最小化系统（Linux 6.12.117 LTS / systemd）+ `.deb` + APT 仓库 + BIOS/UEFI 双引导 live hybrid ISO + 持久化 qcow2（BIOS GRUB + UEFI ESP）；产物位于 `artifacts/debian/` |
| ISO 自定义分区与文件系统 | ✅ 已实现并验证 | `/usr/sbin/virtagent-install`：Debian 安装器风格全屏 TUI（whiptail/newt，`1024x768` 控制台）+ 非交互参数、MBR/GPT、BIOS/UEFI GRUB、独立 `/data` 分区、根分区 ext4/xfs/btrfs、数据分区 ext4/xfs/btrfs/vfat、可选 swap；向导菜单可选择自动分区或手动分区（直接调用 `parted/fdisk/gdisk/sfdisk` 管理磁盘，lsblk 查看分区）并复用已有分区；ISO 内置 `whiptail`、`parted/sfdisk/fdisk/gdisk/sgdisk/lsblk/blkid/wipefs/mkfs.*` |
| ISO 引导式人工安装/root 密码/主网卡 | ✅ 已实现并验证 | Live ISO 启动后 tty1 自动启动**全英文 Debian 安装器风格 TUI** 安装向导（蓝底白字/红色选中行，串口 ttyS0 仍可 `root / virtagent` 登录并运行 TUI，安装后系统恢复 tty1 普通登录）；目标磁盘/引导模式/分区/文件系统/swap/主网卡/逐网卡 DHCP/静态 IP/网关/DNS/连通性结果/SSH 公钥/root 密码隐藏输入二次确认/摘要 Install 确认/安装进度百分比/完成与重启提示全部为 TUI 菜单、输入框、确认框与进度条；**默认自动重启**进入已安装系统（`--no-reboot` 可关闭自动重启）；`virtagent-install --help` 与全部安装提示均为英文；`--yes` 与旧管道模式保持纯文本兼容，支持 `--root-password`/`--root-password-file`、`--primary-nic`、`--ssh-key-source`、`--no-reboot` |
| ISO 安装向导 root SSH 公钥查询 | ✅ 已实现并验证 | 网络配置完成后向导执行 `ping github.com` 连通性检查，仅在 ping 通后触发公钥查询；支持 GitHub/GitLab/Gitee/Codeberg 用户名（`https://<host>/<user>.keys`）及自定义 URL，校验 OpenSSH 公钥格式、忽略非法行并去重，将公钥写入目标系统 `/root/.ssh/authorized_keys`（目录 0700、文件 0600）；非交互模式支持可重复的 `--ssh-key-source github:USER|gitlab:USER|gitee:USER|codeberg:USER|url:https://...` |
| 安装多网卡 IP/DHCP | ✅ 已实现并验证 | 安装器检测物理网卡，交互模式先选择主网卡再逐网卡询问 DHCP/静态 IPv4/CIDR/不配置（可选网关/DNS）；非交互 `--net IFACE:dhcp\|none\|static,IP/CIDR[,GW[,DNS]]` 可重复、`--primary-nic IFACE` 指定主网卡；未指定默认 DHCP；Debian 目标写入 NetworkManager 每网卡 `/etc/NetworkManager/system-connections/10-<iface>.nmconnection`，主网卡路由 metric 100（其余 200）并记录 `/etc/virtagentos/primary-nic` |
| NetworkManager 网络管理工具 | ✅ 已集成并验证 | 标准版与 WiFi 版均打包 `network-manager`（`NetworkManager` 守护进程、`nmcli`、`nmtui`），NetworkManager 替代 systemd-networkd（systemd-networkd 服务/套接字/wait-online 已禁用并屏蔽），保留 systemd-resolved 提供 DNS；Live ISO 自动 DHCP，安装器写入 NetworkManager 静态/DHCP keyfile 并保持主网卡路由优先级 |
| WiFi 双版本独立发布（标准版 / WiFi 版） | ✅ 已实现并验证 | 标准版与 WiFi 版完全独立构建与发布：标准版输出到 `artifacts/debian/`（不含 WiFi 固件/工具，但包含 NetworkManager/nmcli/nmtui，ISO 约 351 MiB）；WiFi 版通过 `scripts/debian-build.sh --wifi` 使用 `debian/packages-wifi.txt` 单独输出到 `artifacts/debian-wifi/`（ISO 约 506 MiB），除 NetworkManager/nmcli 外还集成 `firmware-iwlwifi`（Intel）、`firmware-atheros`（Qualcomm Atheros）、`firmware-realtek`、`firmware-brcm80211`（Broadcom/Cypress）、`firmware-mediatek`（MediaTek/Ralink）、`firmware-misc-nonfree`、`firmware-libertas`（Marvell）、`firmware-ti-connectivity`、`firmware-zd1211`、`atmel-firmware`、`wireless-regdb`、`wpa_supplicant`/`wpa_cli`、`iw`、`rfkill`；两版各自拥有独立 ISO、`.deb`、APT 仓库、qcow2、校验文件与 manifest，并分别验证“无 WiFi”与“含 WiFi” |
| Web 文件管理（仅 `/data`） | ✅ 已实现并验证 | Web“文件管理”页面 + `/api/v1/files*`：目录浏览、多文件上传、下载、新建目录、重命名、递归删除、ISO 列表；根目录 `VIRTAGENT_FILE_ROOT` 默认 `/data`，拒绝绝对路径、`..` 穿越、反斜杠/NUL、符号链接与越界访问；上传原子落盘并写审计 |
| Web 目录磁盘空间使用率 | ✅ 已实现并验证 | `/api/v1/files` 列表响应包含 `diskUsage`，新增 `GET /api/v1/files/usage?path=` 返回当前目录所在文件系统的 `totalBytes`/`usedBytes`/`availableBytes`/`usagePercent`；文件管理页显示进度条、百分比、已用/总计/可用空间，≥80%/≥95% 变色告警；路径校验规则与文件管理一致（拒绝越界与符号链接） |
| PCIe 设备直通（GPU/网卡/NVMe/SSD 等） | ✅ 已实现并验证 | 后端扫描 `/sys/bus/pci/devices`（过滤 PCI 桥）并提供 `GET /api/v1/pci` 与 `virtagent pci list`，展示设备地址/类别/厂商/驱动/IOMMU 组/主显示 GPU 及 IOMMU/VFIO 状态；Web 创建 VM 表单支持多选绑定 PCIe 设备，请求字段 `pciDevices` 经存在性/格式/重复/已被其他 VM 占用校验后写入 libvirt `<hostdev mode='subsystem' type='pci' managed='yes'>` XML，CLI 支持 `vm create --pci ...`，VM 详情显示直通设备 |
| Web 创建 VM 首次从 ISO 启动 | ✅ 已实现并验证 | 创建表单可选择 `/data` 下 `.iso`（文件管理页 ISO 可一键“创建 VM”）；首次启动优先光驱引导，启动成功后自动切换持久定义为磁盘优先；支持 `POST /api/v1/vms/{id}/eject-iso` 与 CLI `vm eject-iso` |
| VM 高级参数（P0/P1） | ✅ 已实现并验证 | 创建后编辑（Web/API `PUT/PATCH /vms/{id}`/CLI `vm update`，运行中支持内存 balloon 与磁盘在线扩容）；UEFI/OVMF + NVRAM；cloud-init NoCloud seed ISO；多磁盘（qcow2/raw、virtio/scsi/sata/ide/usb、cache/io/discard/readonly）；多网卡（virtio/e1000/e1000e/vmxnet3/rtl8139、自定义 MAC）；引导顺序/bootmenu；离线快照创建/恢复/删除（qcow2 + NVRAM）；CPU 模式/型号/拓扑；最大内存/balloon；VNC 监听/固定端口/后端密码；显卡型号/显存/显示器；自动启动；USB 控制器/tablet/USB 透传；PCIe 编辑 |
| 离线克隆虚拟机 | ✅ 已实现并验证 | `POST /vms/{id}/clone`、CLI `vm clone`、Web“克隆”按钮；源 VM 运行中自动 ACPI 关机（5 秒超时强制停止）→ `qemu-img convert` 克隆全部 qcow2/raw 磁盘为独立副本（展开 backing）→ 生成新 UUID/MAC/tap/串口日志/cloud-init seed，复制 UEFI NVRAM 与 VNC/cloud-init 密钥 → 克隆目标初始停止 → **自动重新启动原本运行的源 VM**（失败/取消也恢复）；源 VM 原为停止则保持停止；重名在停止源前拒绝，失败清理副本 |
| KVM 虚拟机生命周期 | ✅ 已实现并在 WSL 验证 | 创建/启动/停止/强制停止/重启/删除；配置持久化；崩溃/异常退出状态更新 |
| 镜像与存储 | ✅ 已实现并验证 | qcow2 导入（上传/本地路径）、列表、删除引用保护、SHA-256 + `qemu-img check` 校验、基于镜像创建增量盘、存储容量统计 |
| 网络与访问 | ✅ 已实现并验证 | 默认桥接 `va-br0`、tap 自动绑定、网桥创建/删除、VNC 后端仅回环、PNG 截图、串口日志 |
| VNC 实时控制台 | ✅ 已实现并验证 | 认证 WebSocket RFB 代理（`GET /api/v1/vms/{id}/vnc`）；Web 内嵌 RFB 3.8 客户端支持画面、键盘、鼠标、右键/滚轮、Ctrl+Alt+Del |
| VNC 开放链接（原生客户端） | ✅ 已实现并验证 | 每台 VM 独立端口（1024–65535，默认关闭、冲突回滚）；`virtagentd` 原生 RFB 代理提供无认证/VNC 密码认证（密钥 `0600`、API 不回显）与 VeNCrypt TLS（自签证书与 SHA-256 指纹） |
| 系统更新 | ✅ 已实现并验证 | Debian 默认使用 **apt**（trixie/updates/security + VirtAgentOS 本地 APT 仓库 + `unattended-upgrades`）；Web“系统更新”页与 `virtagent-update` zip 更新脚本仍保留 |
| 统一 CLI + REST API + Web 控制台 | ✅ 已实现并验证 | `virtagent` 人类可读/JSON；异步任务、审计、事件；Web 登录、虚拟机、VNC、文件管理（仅 `/data`）、镜像、网络、任务中心、系统更新、资源监控、系统状态 |
| Web 系统状态 | ✅ 已实现并验证 | 健康检查、服务状态、存储容量、系统配置、事件与审计；提供 `/api/v1/system/info`、`/api/v1/health`、`/api/v1/storage` 等接口 |
| 资源监控与 SQLite 数据记录 | ✅ 已实现并验证 | Web“资源监控”页实时显示 CPU 使用率/每核心/主频与调频策略、负载、内存/Swap、网卡实时速率与累计流量、磁盘/文件系统占用率、温度传感器、CPU/内存/OS/内核/QEMU/libvirt/SQLite 版本与服务状态；支持设置 CPU 调度策略（`scaling_governor`，写入所有 CPU cpufreq 接口并记录审计/事件/配置快照）；后台周期采样写入 SQLite（`/var/lib/virtagentos/monitor.db`，WAL 模式）的 `metric_samples`/`nic_samples`/`disk_samples`/`config_snapshots` 表，保留期可配置；Web 显示历史趋势图、立即采样、SQLite 数据库统计与配置快照记录 |
| 后台定时任务管理 | ✅ 已实现并验证 | Web“定时任务”页支持新建/修改/删除/启用/停用/立即执行/查看运行日志；任务支持每天指定时间或每周指定星期+时间执行用户输入 Shell 脚本，按调度周期由后台自动触发，脚本输出/退出码/耗时/触发来源持久化保存（每任务最多 50 条、输出截断 16 KiB），脚本超时可配置（默认 300s，1–3600s）；任务定义保存于 `schedules.json`（0600），执行通过统一任务中心 `schedule.run` 记录，写审计与事件 |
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
│   ├── internal/service/            # VM/镜像/文件管理/网络/任务/认证/事件/健康/更新/监控（SQLite）服务
│   ├── internal/vmhost/             # libvirt RPC 封装与域 XML 生成
│   ├── internal/agentclient/        # API 客户端（CLI 使用）
│   ├── internal/webui/dist/         # 原生 SPA（go:embed）
│   └── vendor/                      # 归档的 Go 依赖（离线构建）
├── debian/                          # Debian 13 rootfs 定制、isolinux/GRUB 配置、安装包脚本、APT 源
├── scripts/                         # Debian 构建、安装器、测试与部署脚本
│   ├── debian-build.sh              # 构建 Debian Live ISO / .deb / APT 仓库
│   ├── debian-build-disk.sh         # 构建持久化 qcow2 磁盘镜像
│   ├── virtagent-install            # Debian ISO 引导式安装器（whiptail 全屏 TUI/分区/root 密码/主网卡/多网卡 IP）
│   ├── debian-iso-test.py           # Debian ISO 串口自动化验证（BIOS + UEFI + tty1 安装向导服务）
│   ├── debian-disk-test.py          # 持久磁盘自动化验证（BIOS + UEFI + apt 持久化）
│   ├── install-test.py              # 自定义分区/文件系统/多网卡/root 密码/主网卡安装并回启验证
│   ├── install-wizard-test.py       # 引导式安装向导交互流程端到端验证
│   ├── verify-e2e.sh                # API/CLI 端到端验证
│   ├── vm-params-test.py            # 虚拟机 P0/P1 扩展参数/编辑/快照/自动启动/CLI 验证
│   ├── vm-clone-test.py             # 离线克隆（运行中源自动停止/克隆后重启、停止源、CLI）验证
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

# 3) API/CLI 端到端验证（生命周期、VNC、VNC 开放链接、在线更新、Web 文件管理/目录磁盘空间、PCI 直通 API、系统资源监控/SQLite、定时任务、ISO 首次启动等）
bash scripts/verify-e2e.sh
# 虚拟机 P0/P1 扩展参数验证（UEFI/cloud-init/多磁盘/多网卡/编辑/在线 balloon 与扩容/快照/自动启动/CLI）
python3 scripts/vm-params-test.py
# 离线克隆验证（运行中源 VM 自动停止/克隆/重启、停止源、重复名校验、CLI）
python3 scripts/vm-clone-test.py

# 4) Debian 13.8 (Trixie) 标准版（无 WiFi）构建与验证
bash scripts/debian-build.sh --clean          # 或 make debian-iso
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
bash scripts/debian-build-disk.sh --size-mb 3072
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2

# WiFi 版单独构建与验证（独立目录 artifacts/debian-wifi/）
bash scripts/debian-build.sh --wifi --clean
python3 scripts/debian-iso-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso
bash scripts/debian-build-disk.sh --wifi --size-mb 3072
python3 scripts/debian-disk-test.py --wifi --image artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2

# 自定义分区/文件系统 + root 密码 + 主网卡 + 多网卡 DHCP/静态 IP 安装并回启验证（WiFi 版加 --wifi）
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic

# 交互式安装 TUI 向导（全英文 Debian 安装器风格 whiptail 界面；tty1 自动启动服务、菜单/输入框操作分区/网络/ping 检查与公钥查询/root 密码/进度/重启）端到端验证
python3 scripts/install-wizard-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
python3 scripts/install-wizard-test.py --manual --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso

# 5) Web 控制台无头验证（Windows Node + Edge；需先启动 dev-deploy 与测试更新源，详见 docs/verification.md）
"/mnt/c/Program Files/nodejs/node.exe" scripts/web-ui-smoke.mjs
```

默认账号：Live 环境串口/控制台 `root / virtagent`（tty1 会自动进入安装向导，安装时要求设置新 root 密码；非交互安装未指定 `--root-password` 时保留镜像默认 `virtagent`）；Web/API `admin / virtagent123`（请通过 `/etc/virtagentos/virtagentos.conf` 中 `VIRTAGENT_ADMIN_PASSWORD` 修改）。

## 产物与最新验证结果

### 标准版（原始系统，无 WiFi 固件/工具，`artifacts/debian/`）

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` | 380,633,088 字节（约 363 MiB） | `a603c779ddca02c5a6aabd6cec1f4de8e4393533ac3a1ad999b1a803804a9ace` |
| `artifacts/debian/virtagentos_0.1.0_amd64.deb` | 7,637,750 字节 | `f344cf161a68273047809e29236cb31aa8d73e5d66695e9b76bf8c18a9368eb1` |
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` | 345,374,720 字节（约 329 MiB） | `250d0e0d8cff2baf4fb961b997481e21f324974b72271a209835eceb6bfb9a11` |

### WiFi 版（独立发布，含主流 WiFi 固件与工具链，`artifacts/debian-wifi/`）

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso` | 543,162,368 字节（约 518 MiB） | `0f2b69cd220bf1e0d7f485b01aa87784d24966dbd3d73eb574dca061d323d9e7` |
| `artifacts/debian-wifi/virtagentos_0.1.0_amd64.deb` | 7,637,704 字节 | `dcf9f77d101cce22dc2fa5b9fd43c70cc6c650095b0dc11d923406fe06c6a004` |
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2` | 512,559,104 字节（约 489 MiB） | `b45608e911d6c430d0f099e99b2b3c5736866c3e3a5c64835699002f82bdf0b0` |

- E2E **285/285**、Web UI **70/70**
- Go 单元测试与 `go vet` 通过（含 PCI 设备解析/扫描/校验、libvirt hostdev XML、目录磁盘空间、系统监控采集/SQLite 历史与配置快照/CPU 策略设置、定时任务调度计算/CRUD/启用停用/脚本执行/超时/并发保护/持久化单元测试）
- 系统资源监控：Web“资源监控”页实时展示 CPU/主频/每核心、内存、网卡流量、磁盘占用、硬件/软件状态与历史趋势图；SQLite `monitor.db` 持久化指标与配置快照；CPU 调度策略（`scaling_governor`）可在 Web 设置（无 cpufreq 接口时显示不可用）
- 后台定时任务：Web“定时任务”页创建/编辑/删除/启用/停用/立即执行/日志查看；支持每天或每周指定时间执行 Shell 脚本；任务由后台调度器自动触发，结果和日志持久化并记录到任务中心、审计与事件
- 标准版与 WiFi 版均验证：Debian ISO **34/34**、持久磁盘 **30/30**、自定义安装 BIOS 多网卡 **28/28**、UEFI btrfs+vfat **20/20**（含系统监控 API/SQLite 历史检查与非交互 `--ssh-key-source` 公钥持久化）；两版均包含 `network-manager`/`nmcli`/`nmtui` 且 NetworkManager 服务 active（systemd-networkd 已屏蔽）
- 标准版额外断言不包含 WiFi 固件/工具（但包含 NetworkManager/nmcli）；WiFi 版断言包含上述 WiFi 固件/模块/工具
- 交互式安装向导（全英文；自动分区/手动复用已有分区/分区大小单位校验/文件系统/主网卡/静态 IP/root 密码/网络 ping 检查与 root SSH 公钥查询/安装完成后自动重启）：**31/31**（自动分区）+ **32/32**（手动分区复用）
- 标准版 ISO 约 **363 MiB**（含 `ovmf`/`genisoimage`，rootfs 解压约 645 MiB，qcow2 约 329 MiB）；WiFi 版 ISO 约 **518 MiB**（rootfs 约 975 MiB，qcow2 约 489 MiB）；两版均通过 `apt-get update`、`apt-get install --reinstall virtagentos`、持久磁盘重启与 BIOS/UEFI 安装回启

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
