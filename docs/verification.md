# 验证记录（Debian 13.8 系统）

## 1. 验证环境

| 项 | 值 |
|---|---|
| 日期 | 2027-01-01 |
| 平台 | Windows 主机 + WSL2 Ubuntu 22.04.5 LTS（systemd 运行中，4 vCPU / 4 GB RAM，`/root/workspace/VirtAgentOS`） |
| 内核（WSL 宿主） | 6.18.58.1-microsoft-standard-WSL2 |
| 虚拟化运行模式 | WSL 未开启嵌套虚拟化：`/dev/kvm` 不可用 → `virtagentd` 自动回退 **QEMU TCG**（`domain type='qemu'`）；物理机/开启嵌套虚拟化时自动使用 KVM |
| 宿主机工具 | libvirt 8.0、QEMU 6.2、qemu-img 6.2、iproute2 5.15、Go 1.27.5 |
| 目标系统 | Debian 13.8 (Trixie) amd64、Linux 6.12.117+deb13-amd64、systemd、libvirt 11.3.0、QEMU 10.x |
| 引导固件 | BIOS/isolinux + UEFI/GRUB2；OVMF `/usr/share/ovmf/OVMF.fd` |
| 数据目录 | `/var/lib/virtagentos`；Web 文件管理根目录 `/data` |

> 说明：WSL 侧 `virtagentd` 使用 Ubuntu 自带的 libvirt 8.0 / QEMU 6.2 进行 API/CLI/Web 功能验证；目标 ISO/qcow2 使用 Debian 13 构建的 QEMU 10.x + libvirt 11.3.0（见第 3、4 节）。
> QEMU TCG 下偶发内核 `Oops: int3`/panic（与 TCG 模拟相关），重试启动即可；测试脚本使用 `-smp 1` 降低 TCG 竞争。

## 2. 端到端 API/CLI 验证（`scripts/verify-e2e.sh`）

结果：**285 / 285 通过**（完整日志：`artifacts/verification-e2e.log`）。

| 分组 | 验证内容 | 结果 |
|---|---|---|
| 认证与静态资源 | 未认证访问 `/api/v1/vms` 返回 401；Web `index.html`/`app.js`/`style.css`/`vnc.js` 返回 200 | PASS |
| 虚拟机生命周期 | 创建（异步任务+进度+结果）、启动、查询运行状态（runtime）、截图 PNG、VNC 控制台信息、重启、强制停止、强制停止后状态为 stopped、再次启动 | PASS |
| VNC 代理（`scripts/vnc-ws-test.py`） | `/console` 返回活跃状态、`ws://` 代理地址、`transport=websocket-rfb`、`proxy=true`、回环后端监听；未认证 WebSocket 升级返回 401、未知 VM 返回 404、已停止 VM 返回 409；活跃 VM 完成 WebSocket 101 升级、RFB 3.8 None 认证握手、ServerInit 分辨率、Raw FramebufferUpdate 且像素非全黑；通过代理发送键盘/鼠标事件后会话保持响应并正常关闭（16 项） | PASS |
| 异常退出检测 | `kill -9` QEMU 进程后，后台同步将状态更新为 `crashed`，写入事件与审计 | PASS |
| VNC 开放链接 API/协议（`scripts/vnc-share-test.py`，67 项） | 默认关闭且不监听；认证/端口/TLS 配置校验；无认证与 VNC 密码认证（密钥文件 `0600`、API/元数据不回显）；TLS/VeNCrypt 子类型会话与证书指纹；切换认证/TLS/端口；端口占用 409 并回滚；跨 VM 端口唯一；禁用/重新启用；删除清理；QEMU VNC 后端始终仅回环 | PASS |
| VNC 开放链接重启恢复与停止状态 | `systemctl restart virtagentd` 后恢复监听、复用证书与 TLS 会话（8 项）；停止 VM 后状态 `vm-stopped`、新连接立即关闭（9 项） | PASS |
| 在线系统更新（`scripts/update-test.py`，77 项） | 沙箱根目录 + 更新脚本/REST API 全链路：读取 HTTP 源 `index.json`、下载/校验 SHA-256、解压校验、备份、原子替换（含内核）、安装后校验；升级成功状态、`rebootRequired` 与提示；本地备份回退与源版本包回退；冲突包失败自动回滚；HTTPS 更新源自签 CA；API 错误码/互斥/清理 | PASS |
| 配置持久化 | `systemctl restart virtagentd` 后虚拟机配置、磁盘与已启用 VNC 开放链接监听恢复 | PASS |
| 镜像管理 | qcow2 上传导入、列表、`qemu-img check` + SHA-256 校验、基于镜像创建 VM、引用保护删除、解除引用后删除 | PASS |
| Web 文件管理（33 项） | 未认证 `/files` 401；根目录 `/data`；列表与 `/files/usage` 返回目录磁盘空间使用率（总/已用/可用/百分比），越界路径拒绝；路径穿越 `../etc/passwd`、`%2Fetc%2Fpasswd`、`/etc/passwd`、`a/../../etc/passwd` 全部 400；嵌套 mkdir、上传、列表、下载、重命名；符号链接目录/文件下载与覆盖 403 且 `/data` 外文件未变；覆盖普通文件成功；删除根 400；递归删除目录成功；上传 `.iso` 后 `/isos` 列表、`vm create --iso` 元数据与 cdrom-first XML、首次启动后自动切换 disk-first、运行中 eject-iso 成功、非 `/data` ISO 被拒绝 | PASS |
| 网络 | 列出 `va-br0`、创建/删除 `va-br1`；VM 运行时 tap 自动绑定网桥 | PASS |
| PCIe 直通 API | 未认证 `/pci` 返回 401；`GET /pci` 返回设备列表与 IOMMU/VFIO 状态；`vm create --pci bogus` 等非法地址被拒绝 | PASS |
| 系统资源监控与 SQLite | 未认证 `/monitor/snapshot` 401；认证后返回 CPU/主频/每核心、内存、网卡、磁盘、OS/硬件/软件、CPU 策略、SQLite 统计与配置信息；`POST /monitor/sample` 立即采样；`GET /monitor/history` 返回 SQLite 时间序列并拒绝非法窗口；`GET /monitor/config-history` 返回脱敏配置快照；`/monitor/cpu-policy` 读取策略并拒绝非法/不支持设置；直接校验 `monitor.db` 的 `metric_samples`/`nic_samples`/`disk_samples`/`config_snapshots` 表与记录；`/system/info` 暴露监控配置 | PASS |
| 定时任务（12 项） | 未认证 `/schedules` 401；非法调度/时间/星期拒绝 400；创建每天任务返回 ID/`nextRunAt`；列表包含任务；修改为每周五 18:45 且停用后 `nextRunAt` 清空；启停接口切换；立即执行返回 202 `schedule.run` 任务并捕获脚本输出；运行历史保存输出/退出码/触发来源；任务元数据更新 `lastStatus/runCount/lastExitCode`；任务中心列出 `schedule.run`；删除任务并清理运行日志（GET 404、日志文件移除） | PASS |
| 任务/事件/审计/健康 | `/tasks`、`/events`、`/audit`、`/health` 返回预期内容 | PASS |
| 错误处理 | 缺失 VM 错误、非法 VM 名称拒绝 | PASS |

## 3. Web 控制台验证（`scripts/web-ui-smoke.mjs`，Windows Edge Headless + CDP）

结果：**77 / 77 通过**（页面截图：`artifacts/web-ui-smoke*.png`（含 `web-ui-smoke-monitor.png`、`web-ui-smoke-schedules.png`）；完整日志：`artifacts/verification-web.log`；CPU 调度策略 Web 设置测试使用临时 fixture cpufreq sysfs 注入后恢复真实环境；在线更新 UI 验证使用 `scripts/update-fixture-server.py` 提供测试更新源；Windows Edge 通过 `VIRTAGENT_WEB=http://<WSL-IP>:8080` 访问 WSL 开发服务，避免与宿主机 8080 Hyper-V/portproxy 冲突）。

| 验证内容 | 结果 |
|---|---|
| 登录页渲染、登录成功跳转 `#/vms`、虚拟机列表页渲染 | PASS |
| 创建表单包含“首次启动 ISO 镜像”选择器（列出 `/data` 下 `.iso`）、PCIe 直通设备选择器与 IOMMU/VFIO 状态；通过 Web 表单创建 VM 并跳转详情页；详情页渲染离线“克隆”操作按钮 | PASS |
| 编辑表单预填 VM 名称并渲染 UEFI/CPU/磁盘/网卡/cloud-init/视频等高级选项；通过 UI 修改描述、追加磁盘（scsi/cache none）与追加网卡（e1000）并保存，详情页显示扩展磁盘总线与网卡型号；通过 UI 创建快照、恢复（标记当前）、删除快照 | PASS |
| 启动后状态更新为运行中；“刷新截图”自动加载 PNG 预览（`naturalWidth > 0`） | PASS |
| 打开 VNC 模态框；RFB 3.8 握手、FramebufferUpdate、canvas 非全黑像素；CDP 发送鼠标/键盘事件后代理统计增长且会话保持；关闭模态框释放会话；无未捕获 JS 异常 | PASS |
| “VNC 开放链接”卡片默认关闭、预填下一个可用端口、表单输入经过 3 秒自动刷新不被覆盖；通过 UI 启用密码 + TLS 后显示“监听中”、`vnc://` 地址与 `SHA256:` 指纹；外部端口返回原生 `RFB 003.008` 横幅；密码不回显；强制停止后显示“虚拟机未运行”；删除 VM 后返回列表 | PASS |
| 镜像管理页渲染；文件管理页渲染上传/新建目录控件与列表，并显示当前目录所在磁盘使用率进度条/百分比/已用-总计-可用详情；通过 UI 新建目录并显示、清理成功；网络页显示 `va-br0`；任务中心列出 `vm.create`；系统状态页显示 libvirt 健康 | PASS |
| 资源监控页渲染 CPU/内存/网络/磁盘实时摘要、CPU 主频与每核心、负载、硬件/OS/软件与服务状态、CPU 调度策略控件、SQLite 数据库与配置快照、4 个历史趋势图；点击“立即采样”写入新记录；fixture cpufreq 下通过 Web UI 应用 `performance` 策略并通过 API 确认后恢复 | PASS |
| 定时任务页渲染脚本表单与任务列表；通过 UI 创建每天 03:15 任务并显示；编辑为每周五 18:45 且停用；点击切换启用；立即执行脚本并显示成功/累计次数；打开日志面板显示捕获输出（含手动触发环境变量）；删除任务后从列表移除 | PASS |
| 系统更新页渲染版本信息、更新源表单与版本列表；非法源地址报错；保存测试源后列出 0.3.0/0.2.0/0.1.0；UI 升级到 0.2.0 显示成功+重启提示；本地备份回退到 0.1.0；冲突 0.3.0 失败自动回滚并显示错误；更新历史列出 apply/rollback/failed；无未捕获 JS 异常 | PASS |

## 4. Debian 13.8 (Trixie) ISO、持久磁盘与安装验证

构建产物（两套独立发布）：

**标准版（无 WiFi 固件/工具，`artifacts/debian/`）**

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` | 380,633,088 字节（约 363 MiB） | `a603c779ddca02c5a6aabd6cec1f4de8e4393533ac3a1ad999b1a803804a9ace` |
| `artifacts/debian/virtagentos_0.1.0_amd64.deb` | 7,637,750 字节 | `f344cf161a68273047809e29236cb31aa8d73e5d66695e9b76bf8c18a9368eb1` |
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` | 345,374,720 字节（约 329 MiB） | `250d0e0d8cff2baf4fb961b997481e21f324974b72271a209835eceb6bfb9a11` |

**WiFi 版（独立发布，含主流 WiFi 固件/工具链，`artifacts/debian-wifi/`）**

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso` | 543,162,368 字节（约 518 MiB） | `0f2b69cd220bf1e0d7f485b01aa87784d24966dbd3d73eb574dca061d323d9e7` |
| `artifacts/debian-wifi/virtagentos_0.1.0_amd64.deb` | 7,637,704 字节 | `dcf9f77d101cce22dc2fa5b9fd43c70cc6c650095b0dc11d923406fe06c6a004` |
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2` | 512,559,104 字节（约 489 MiB） | `b45608e911d6c430d0f099e99b2b3c5736866c3e3a5c64835699002f82bdf0b0` |

- 基础系统：Debian 13.8 Trixie amd64 最小 rootfs（`mmdebstrap --variant=minbase`，内核 `6.12.117+deb13-amd64`，systemd，libvirt 11.3.0 + QEMU 10.x）；标准版与 WiFi 版分别独立 `mmdebstrap --clean` 构建，各自拥有独立 ISO、`.deb`、APT 仓库、qcow2、校验文件与 manifest；两版均包含 `network-manager`（`NetworkManager`/`nmcli`/`nmtui`）、`whiptail`（TUI 安装器）、`ovmf`（UEFI 虚拟机固件）与 `genisoimage`（cloud-init seed ISO），systemd-networkd 已禁用并屏蔽，保留 `systemd-resolved` 提供 DNS；安装器写入 NetworkManager `.nmconnection` 配置（静态/DHCP + route-metric），安装完成默认自动重启
- WiFi 驱动/固件（仅 WiFi 版）：通过 `debian/packages-wifi.txt` 集成 `firmware-iwlwifi`（Intel）、`firmware-atheros`（Qualcomm Atheros）、`firmware-realtek`、`firmware-brcm80211`（Broadcom/Cypress）、`firmware-mediatek`（MediaTek/Ralink）、`firmware-misc-nonfree`、`firmware-libertas`（Marvell）、`firmware-ti-connectivity`、`firmware-zd1211`、`atmel-firmware` 以及 `wireless-regdb`、`wpasupplicant`（`wpa_supplicant`/`wpa_cli`）、`iw`、`rfkill`；内核 6.12 LTS 自带 iwlwifi/ath/rtw/mt76/brcmfmac 等无线模块。标准版不安装以上 WiFi 固件包与工具（保留 NetworkManager/nmcli）并验证其缺失；WiFi 版验证固件文件、内核模块与工具存在可用
- 引导：BIOS/isolinux + UEFI/GRUB2 2.12（El Torito BIOS/UEFI + isohybrid MBR + GPT EFI System Partition，`debian/patch-gpt-esp.py` 修正）
- 更新：`/etc/apt/sources.list` 配置 `trixie` / `trixie-updates` / `trixie-security`；`/etc/apt/sources.list.d/virtagentos.list` 指向本地 `file:/opt/virtagentos/apt` 仓库，`unattended-upgrades`/apt-daily 定时器已启用
- 文件目录：`/data` 在 rootfs 中创建；Web 文件管理仅允许访问 `/data`；AppArmor libvirt 本地规则放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper
- 安全裁剪：`debian/install-in-rootfs.sh` 删除文档/man/info/lintian/bash-completion/locale、未使用的 `qemu-system-i386`/`qemu-system-x86_64-microvm`、非 x86 QEMU 固件、`hwdb.d` 源文件及 GRUB monolithic EFI 镜像，并通过 `/etc/dpkg/dpkg.cfg.d/99-virtagentos-trim` 的 `path-exclude` 持久排除，避免后续 apt/dpkg 升级重新装回。标准版 ISO 约 **363 MiB**（含 `ovmf`/`genisoimage`，rootfs 解压约 645 MiB，qcow2 约 329 MiB）；WiFi 版 ISO 约 **518 MiB**（rootfs 约 975 MiB，qcow2 约 489 MiB）；两版均验证 `apt-get update`、`apt-get install --reinstall virtagentos`、持续性磁盘重启、BIOS/UEFI 自定义安装、交互向导（含自动重启）与各自的 WiFi 缺失/就绪断言

### 4.1 Live ISO 验证（`scripts/debian-iso-test.py`）

结果：标准版 **36 / 36 通过**（BIOS 18 项 + UEFI/OVMF 18 项，含不包含 WiFi 固件/工具、监控 API/SQLite 历史、`1024x768` 控制台分辨率与 `whiptail` TUI 组件断言；日志 `artifacts/verification-debian-iso.log`）；WiFi 版 **36 / 36 通过**（BIOS 18 项 + UEFI/OVMF 18 项，含 WiFi 固件/模块/工具存在、监控与 `1024x768`/`whiptail` 断言；日志 `artifacts/verification-debian-iso-wifi.log`）。

- 两种模式均验证：登录、Debian 13 用户态、Linux 6.12 LTS、systemd 服务（`virtagentd`/`libvirtd`/`ssh`/`NetworkManager`/`systemd-resolved`）全部 active、无 failed unit、health API ok、`.deb` 已安装、`apt-get update` 成功、`apt-cache policy` 识别 VirtAgentOS 本地仓库、`apt-get install --reinstall virtagentos` 成功、CLI 登录与 `vm list` 正常
- `/data`、自定义分区安装器 `/usr/sbin/virtagent-install`、磁盘/文件系统工具（`sfdisk`、`parted`、`sgdisk`、`gdisk`、`fdisk`、`mkfs.ext4`、`mkfs.xfs`、`mkfs.btrfs`、`mkfs.vfat`、`lsblk`、`blkid`、`wipefs`、`grub-install`）与 `nmcli` 均就绪
- 标准版断言不包含 WiFi 固件包、`/lib/firmware/iwlwifi-*.ucode` 与 `wpa_supplicant`/`wpa_cli`/`iw`/`rfkill`（但包含 NetworkManager/nmcli）；WiFi 版断言全部固件包 `install ok installed`，`/lib/firmware/iwlwifi-*.ucode`、`ath10k`/`ath11k`/`ath12k`、`rtw88`/`rtw89`/`rtlwifi`、`mediatek`、`brcm`、`mrvl`、`regulatory.db` 等固件文件存在，`wpa_supplicant`/`wpa_cli`/`iw`/`rfkill` 可执行，`modinfo iwlwifi`/`mt7921e`/`ath11k_pci`/`rtw89_pci`/`brcmfmac` 均可识别内核模块；两版均断言 `ping`/`curl` 与安装器 `--ssh-key-source` 帮助就绪
- Live ISO 启动后 `virtagent-install-tty1.service` 为 active，`getty@tty1.service` 因 `ConditionKernelCommandLine=!boot=live` 被抑制（`ConditionResult=no`、inactive）；串口 ttyS0 保持可用登录
- Live 系统内 Web 文件管理 API：上传、下载内容、路径穿越 `..%2Fetc` 返回 400、删除清理均正常
- Live/安装工具包含 `iputils-ping`（`ping`）、`curl`、`ca-certificates`、`openssh-server`，安装器 `--help` 包含 `--ssh-key-source`，支持网卡配置后的 `ping github.com` 连通性检查与 SSH 公钥查询

### 4.2 持久化磁盘验证（`scripts/debian-disk-test.py`）

结果：标准版 **30 / 30 通过**（日志 `artifacts/verification-debian-disk.log`）；WiFi 版 **30 / 30 通过**（日志 `artifacts/verification-debian-disk-wifi.log`）。两版 BIOS 与 UEFI 均从 qcow2 启动并登录；Debian 13 + Linux 6.12 LTS；systemd 服务（含 `NetworkManager`）全 active/无 failed；health API ok；监控 snapshot/sample/history API 与 `monitor.db` 在持久磁盘正常；`apt-get update`、`apt-cache policy`、`apt-get install --reinstall virtagentos` 成功；标准版两种模式均验证包含 NetworkManager/nmcli 且不包含 WiFi 固件/工具，WiFi 版两种模式均验证主流 WiFi 固件包/固件文件/内核模块（iwlwifi、mt7921e、ath11k_pci、rtw89_pci、brcmfmac）与 `wpa_supplicant`/`iw`/`rfkill` 工具就绪；UEFI 写入标记文件并重启同一磁盘后标记文件、`/var/lib/apt/lists` 与 `virtagentos` 安装状态均持久保留；测试使用临时副本，发布 qcow2 哈希前后一致。

### 4.3 自定义分区/文件系统、root 密码与多网卡安装验证（`scripts/install-test.py`）

- **标准版 BIOS/MBR**：根分区 ext4 3 GiB + 独立 `/data` xfs，双网卡 `ens3` DHCP + `ens4` 静态 `10.20.30.40/24`（网关 `10.20.30.1`、DNS `223.5.5.5;1.1.1.1`），显式指定 `ens4` 为主网卡并设置新 root 密码；非交互安装通过 `--ssh-key-source url:http://10.0.2.2:<port>/install-test.keys` 在 `ping github.com` 成功后拉取测试公钥；安装后从磁盘经 GRUB BIOS 启动，使用新 root 密码登录验证 `/` ext4、`/data` xfs、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID` 引导参数、`virtagentd` health API、`/data` 文件管理配置、`/root/.ssh` 与 `authorized_keys` 权限 `0700`/`0600` 且恰好包含 1 条拉取公钥、NetworkManager 服务 active + `nmcli` 可用、安装后系统不包含 WiFi 固件/工具、`/etc/virtagentos/primary-nic` 持久化、`/etc/NetworkManager/system-connections/10-<网卡>.nmconnection` 每网卡 profile 与运行态双网卡 DHCP/静态 IP/DNS、主网卡 `route-metric=100`/备用 DHCP `route-metric=200` 且默认路由优先主网卡：**28 / 28 PASS**（日志 `artifacts/verification-install-debian-bios.log`）。
- **标准版 UEFI/GPT**：64 MiB ESP + 根分区 btrfs 3 GiB + 独立 `/data` vfat，单网卡主网卡配置并设置新 root 密码，同时通过 `--ssh-key-source` 拉取公钥；安装后经 UEFI/OVMF + GRUB 启动并以新 root 密码登录，验证 ESP 引导、btrfs/vfat 挂载、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID`、health API、文件管理配置、`/root/.ssh/authorized_keys` 权限与内容、NetworkManager/nmcli 就绪、安装后系统不包含 WiFi 固件/工具、`primary-nic` 持久化与每网卡 profile：**20 / 20 PASS**（日志 `artifacts/verification-install-debian-uefi.log`）。
- **WiFi 版 BIOS/MBR / UEFI/GPT**：使用 `--wifi` 基于 `artifacts/debian-wifi/...-wifi.iso` 重复上述两种安装流程，安装后系统验证包含 NetworkManager/nmcli、非交互拉取的 root SSH 公钥与主流 WiFi 固件/模块/工具：BIOS **28 / 28 PASS**（`artifacts/verification-install-debian-bios-wifi.log`）、UEFI **20 / 20 PASS**（`artifacts/verification-install-debian-uefi-wifi.log`）。

### 4.4 交互式安装 TUI 向导验证（`scripts/install-wizard-test.py`）

结果：标准版自动分区 **41 / 41 通过**（日志 `artifacts/verification-install-debian-wizard.log`；串口交互日志 `logs/install-wizard-live.log`、`logs/install-wizard-installed.log`）。安装向导为 **Debian 安装器风格 whiptail/newt 全屏 TUI**：测试通过串口按键驱动菜单/输入框/密码框/确认框/进度条，验证英文界面、`virtagent-install --help` 文档包含 `--ssh-key-source`、backtitle `VirtAgentOS Installer - Debian 13 (Trixie)`、蓝底配色转义序列（`\x1b[44m`，TUI 模式强制 `TERM=linux`）、内核参数 `video=1024x768` 与实际 framebuffer 分辨率 `1024,768`、未手工设置终端大小时自动补齐 80x24 画布。BIOS Live ISO（双 virtio 网卡 + 6G 空白磁盘）启动后验证 tty1 自动安装服务 active，然后在串口登录执行 `virtagent-install`：TUI 磁盘菜单选择 `/dev/vda` → Boot mode 菜单选择 `bios` → Partition table 菜单选择 `mbr` → Partitioning method 菜单选择自动分区 → Data partition 确认框选择 Yes → 数据分区大小默认 `rest` → 数据分区文件系统菜单选择 `xfs` → 根分区大小输入框输入裸数字 `4` 弹出 `Invalid partition size` / `Please include a unit (G or M)` 对话框校验并重新询问，随后输入 `3G` → SWAP 输入框留空 → 根文件系统菜单选择 `ext4`。网络阶段通过 TUI 菜单选择第 2 张网卡 `ens4` 为主网卡并配置静态 `10.20.30.40/24`（网关 `10.20.30.1`、DNS `223.5.5.5;1.1.1.1`），`ens3` 选择 DHCP；随后弹出 `ping github.com` 成功结果对话框并进入包含 GitHub/GitLab/Gitee/Codeberg/自定义 URL 的公钥来源菜单；测试选择自定义 URL 指向本地 fixture 服务（`http://10.0.2.2:<port>/wizard-test.keys`，含 1 条合法 ed25519 公钥与 1 条非法行），验证拉取结果对话框显示 `Added 1 SSH public key(s)` 并忽略非法行；选择 Done 后在密码框中隐藏输入并二次确认 root 密码；摘要对话框显示 root 3072 MiB ext4、数据 3070 MiB xfs 独立 `/data`、主网卡、密码已设置、公钥数量/来源，默认按钮 `Install` 确认；随后显示 `Installing VirtAgentOS` 百分比进度条对话框，完成对话框显示 `Installation complete.`，按 Enter 后显示 `Rebooting into the installed system in 2 seconds...` 并触发**自动重启**（QEMU 收到重启请求退出），无需人工确认。随后从安装磁盘经 GRUB BIOS 启动并以新 root 密码登录，验证 `/` ext4、`/data` xfs 独立分区、`/etc/virtagentos/primary-nic`、`/etc/NetworkManager/system-connections/10-ens4.nmconnection`（静态 IP/网关/DNS、`route-metric=100`）、`10-ens3.nmconnection`（DHCP、`route-metric=200`）、双网卡运行态地址、默认路由经主网卡 metric 100、`/data` 可写、已安装系统 NetworkManager 服务 active、`getty@tty1` active 且 `virtagent-install-tty1.service` 因非 `boot=live` 不启动，以及 `/root/.ssh` 与 `/root/.ssh/authorized_keys` 权限为 `0700`/`0600`、`authorized_keys` 恰好包含 1 条测试公钥且不包含 fixture 中的非法行。

手动分区路径验证（`python3 scripts/install-wizard-test.py --manual ...`，日志 `artifacts/verification-install-debian-wizard-manual.log`、`logs/install-wizard-manual-live.log`、`logs/install-wizard-manual-installed.log`）：**44 / 44 通过**。预先用 `sfdisk` 创建 `/dev/vda1`（可引导）与 `/dev/vda2` 后，向导通过 TUI 选择“Manual partitioning / reuse existing partitions” → Manual partitioning 菜单列出 `parted`/`fdisk`/`gdisk`/`sfdisk`/`lsblk`，选择 lsblk `Block devices` 对话框查看已有分区 → Continue with current partitions → Root partition 菜单选择 `/dev/vda1` → Data partition 菜单选择 `/dev/vda2` → Swap partition 菜单选择不使用 → 根 ext4 / 数据 xfs 文件系统菜单 → 其余网络/主网卡/ping 检查/公钥查询/root 密码/摘要 Install/进度条/完成对话框/自动重启与自动分区一致并通过；确认 `--existing-root/--existing-data` 的核心手动复用流程与 TUI 菜单可用。

### 4.5 Web 目录磁盘空间与 PCIe 直通功能验证

- **目录磁盘空间**：`FileService.DiskUsage` 单元测试验证根目录/子目录 `totalBytes/usedBytes/availableBytes/usagePercent` 及路径穿越/符号链接拒绝；E2E 验证 `/api/v1/files?path=` 响应包含 `diskUsage`、`GET /api/v1/files/usage` 返回磁盘空间、越界路径拒绝（全部通过）；Web 无头验证文件管理页显示进度条、百分比与已用/总计/可用详情。
- **最终产物构建验证**：包含目录磁盘空间、PCI 直通、安装向导公钥查询、系统资源监控/SQLite、后台定时任务、**whiptail/newt Debian 安装器风格 TUI + 1024x768 分辨率**、**虚拟机 P0/P1 高级参数（UEFI/cloud-init/多磁盘/多网卡/编辑/快照/balloon/USB 等）** 与 **离线克隆虚拟机** 的新版标准版/WiFi 版 ISO 与 qcow2 重新干净构建后，已重跑 `debian-iso-test.py`（两版各 **36 / 36**，校验 `whiptail`、`ovmf`、`genisoimage` 与 `video=1024x768`/GRUB `gfxmode`）与 `debian-disk-test.py`（两版各 **30 / 30**）；安装向导与 `--yes` 安装测试（TUI 自动分区 **41 / 41**、手动分区复用 **44 / 44**、两版 BIOS **28 / 28**、UEFI **20 / 20**）在相同安装器/镜像配方构建上通过；同时 `scripts/vm-params-test.py` **45 / 45**、`scripts/vm-clone-test.py` **23 / 23**、`scripts/verify-e2e.sh` **285 / 285**、Web 无头 **77 / 77** 通过，并验证 `.deb` 内嵌二进制包含目录磁盘空间、PCI 直通、SQLite 监控、定时任务、虚拟机扩展参数、离线克隆与前端代码。
- Web 资源监控与 SQLite 数据记录：Go 单元测试覆盖 CPU/内存/网络/磁盘采集、CPU 频率/策略解析、SQLite 建表/写入/历史降采样/配置快照脱敏与持久化重开、虚构 sysfs 下 `SetCPUGovernor` 写入全部 CPU 与非法/不支持策略拒绝；E2E 验证 `/monitor/snapshot` 未认证 401、认证后返回 CPU/内存/网卡/磁盘/频率/硬件/软件/配置/CPU 策略，`POST /monitor/sample` 立即采样、`GET /monitor/history?window=15m` 返回 SQLite 时间序列并拒绝非法窗口、`GET /monitor/config-history` 返回脱敏配置快照、`GET /monitor/cpu-policy`/非法 `PUT`、直接检查 `monitor.db` 中 `metric_samples`/`nic_samples`/`disk_samples`/`config_snapshots` 表与记录；Web 无头验证资源监控页摘要/CPU 主频与每核心/内存/网卡/磁盘/硬件与 OS 信息/4 个历史趋势图/软件与配置/SQLite 统计/配置快照/立即采样，并在 fixture cpufreq sysfs 下通过 Web UI 将 CPU 策略从 `powersave` 切换为 `performance` 后通过 API 确认生效（测试后恢复）；无 cpufreq 的 WSL/虚拟机环境下页面明确显示不支持并禁用控件。
- **PCIe 直通**：`PCIService` 单元测试使用临时 sysfs fixture 验证 GPU/网卡/NVMe 设备扫描、PCI 桥过滤、厂商/类别/驱动/IOMMU 组/boot_vga 解析、IOMMU/VFIO 状态、地址规范化/重复/不存在拒绝；`vmhost` 单元测试验证 `hostdev mode='subsystem' type='pci' managed='yes'` 多设备 XML；E2E 验证 `/pci` 需认证、返回设备列表与状态、`vm create --pci bogus` 拒绝非法地址；Web 无头验证创建表单 PCIe 直通选择区渲染。实际硬件直通启动需宿主机在 BIOS/内核开启 IOMMU（Intel VT-d/AMD-Vi）并启用 VFIO。

### 4.7 虚拟机 P0/P1 高级参数验证

- **Go 单元测试**：`vmhost` 新增 `TestBuildDomainXMLAdvancedP0P1`（UEFI loader/NVRAM、CPU custom 型号与 topology、最大/当前内存、多磁盘 bus/cache/io/discard/readonly、多网卡 model、bootOrder/bootmenu、cloud-init 光驱、VNC 固定端口与密码、QXL 显存/heads、USB xhci/tablet/hostdev、ISO/cloud-init 保留 sda/sdb）与 `TestDiskTargetDevs`；`service` 新增 `TestCPUValidation`、`TestBootAndDisplayValidation`、`TestCloudInitConfigAndSeed`（含 genisoimage 生成 CIDATA seed ISO 并检查 user-data/meta-data、临时明文文件清理）、`TestDiskValidationDefaults`。
- **端到端验证（`scripts/vm-params-test.py`，日志 `artifacts/verification-vm-params.log`）**：**45 / 45 通过**。验证高级创建（UEFI/OVMF+NVRAM 独立用例：OVMF pflash loader、每 VM NVRAM 文件、快照 NVRAM 备份与恢复/删除；以及 custom CPU 型号+topology、maxMemory balloon、双磁盘含 scsi/cache/io/discard、双网卡含 e1000、bootOrder+bootmenu、cloud-init seed ISO 含 `#cloud-config`/主机名/密码/SSH 公钥、VNC 密码仅写不泄露、QXL 显存/heads、USB xhci/tablet）通过 `virsh dumpxml --security-info` 检查 XML 及 VM JSON 字段；停止态编辑（描述、内存上限、追加 sata 磁盘、切换 virtio 显卡、VNC 后端密码更新/清除）与 `virsh` 复查；启动后完整表单编辑（描述变更、结构未变）、在线内存 balloon 调整（`DomainSetMemoryFlags`）与 qcow2 在线磁盘扩容（`DomainBlockResize`），并确认运行中结构变更被 400 拒绝并提示关机；离线快照创建（`qemu-img snapshot -l` 确认写入 qcow2 元数据）、restore/current 标记、删除、运行中拒绝快照；USB vendor:product hostdev XML；CLI `vm create` 扩展参数、`vm update` 描述+扩容、`vm snapshot create/list/revert/delete`；`systemctl restart virtagentd` 后 `autoStart` 虚拟机自动启动。
- **Web 无头验证**：`scripts/web-ui-smoke.mjs` 通过编辑表单修改描述、追加 SCSI 磁盘与 e1000 网卡，详情页展示扩展配置；详情页渲染“克隆”操作按钮；通过 UI 创建/恢复/删除快照，全程无未捕获 JS 异常（完整 77/77）。

### 4.8 离线克隆虚拟机验证（`scripts/vm-clone-test.py`）

- **端到端验证（日志 `artifacts/verification-vm-clone.log`）**：**23 / 23 通过**。创建 UEFI/cloud-init/双磁盘/双网卡/CPU 配置/VNC 密码/USB 源虚拟机并启动；调用 `POST /vms/{id}/clone` 创建克隆（异步任务 `vm.clone`）：验证运行中的源 VM 被自动停止（优雅关机超时后强制停止）、克隆完成后**源 VM 自动恢复运行**；克隆目标初始状态为 `stopped`、新 UUID/名称/描述；两块磁盘均生成新路径独立文件（保留 format/bus/cache/io/discard/容量等选项，清除 backing imageId），源盘文件保持不变，停止后 `qemu-img compare -q` 验证克隆盘与源盘虚拟内容一致；每张网卡保留 network/model 且生成全局唯一新 MAC 与新 tap；CPU/内存/最大内存/固件/引导/显卡/USB/VNC 密码标记等配置复制；VNC 后端密码密钥复制并在 `virsh dumpxml --security-info` 中生效；cloud-init seed ISO 为克隆重新生成（含主机名/密码/SSH 公钥）；UEFI NVRAM 文件复制到克隆独立文件；克隆 VM 可独立启动；重复名称克隆任务失败且不会停止运行中的源 VM；停止状态的源 VM 克隆后源与克隆均保持 `stopped`；CLI `virtagent vm clone` 正常完成并输出新 VM JSON。
- **Web 无头验证**：详情页渲染“克隆”按钮，完整 Web 测试 **77 / 77** 通过。

### 4.6 后台定时任务功能验证

- **单元测试（`internal/service/schedules_test.go`）**：覆盖每天/每周（含周一与周日边界）下次执行时间计算、严格晚于当前时间、输入校验（名称/脚本/调度类型/时间格式/星期/超时/工作目录）、CRUD 与 0600 持久化重载、启用/停用、手动脚本执行与输出/环境变量捕获、失败退出码 7、1 秒超时终止 `sleep` 脚本、运行中重复触发/删除返回 `ErrScheduleBusy`、运行历史与事件、到期自动触发 `checkDue` 及停用跳过、服务重启后过期 `nextRunAt` 推进而不补跑。
- **E2E**：覆盖未认证 401、非法参数 400、创建/列表/更新为每周停用/启用、立即执行返回 202 任务并通过任务中心轮询成功、运行历史输出/退出码、任务状态与计数更新、任务中心列出 `schedule.run`、删除任务并清理日志文件（12 项全部通过）。
- **Web UI**：无头浏览器通过表单创建每天 03:15 任务、编辑为每周五 18:45 并停用、点击启用、立即执行并显示成功/累计次数、打开日志面板查看输出、删除任务，全程无 JS 异常。
- **调度执行说明**：后台调度器每 2 秒检查到期任务，按服务本地时区计算；脚本经 `/bin/sh -c` 以 `virtagentd` 服务权限执行（Debian 为 root，等同宿主机 root 权限），单任务并发保护，超时/取消终止整个进程组；任务定义持久化于 `<dataDir>/schedules.json`（0600），运行日志位于 `<dataDir>/schedule-runs/`（每任务最多 50 条、单次输出截断 16 KiB）。

## 5. Go 单元测试与静态检查

```bash
cd backend
GOPROXY=off go test -mod=vendor ./...
GOPROXY=off go vet -mod=vendor ./...
```

`internal/service`（文件管理路径校验/符号链接防护/CRUD/ISO 校验/目录磁盘空间、PCI 设备扫描与地址校验/冲突输入、监控采集/SQLite/CPU 策略、定时任务调度/CRUD/脚本执行/超时/持久化）与 `internal/vmhost`（ISO cdrom-first XML 与 PCI hostdev XML）测试通过；`internal/util` 覆盖 PCI 地址解析与规范化。

## 6. 持续验证命令

```bash
# 重建 Go 二进制 + 部署到 WSL
make build-go
bash scripts/dev-deploy.sh

# API/CLI 端到端验证（285 项）
bash scripts/verify-e2e.sh | tee artifacts/verification-e2e.log

# Web 控制台验证（Windows 侧 Node + Edge；需更新测试源与 WSL 地址）
python3 scripts/update-fixture-server.py --dir /tmp/virtagent-update-fixture --port 19090 \
  --prepare-root /var/lib/virtagentos/update-root --data-dir /var/lib/virtagentos
# 设置 VIRTAGENT_WEB=http://<WSL-IP>:8080 与 VIRTAGENT_UPDATE_SOURCE=http://127.0.0.1:19090/
node scripts/web-ui-smoke.mjs | tee artifacts/verification-web.log

# Debian 标准版构建与验证
bash scripts/debian-build.sh --clean
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
bash scripts/debian-build-disk.sh --size-mb 3072
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
python3 scripts/install-wizard-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
python3 scripts/install-wizard-test.py --manual --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso

# Debian WiFi 版独立构建与验证
bash scripts/debian-build.sh --wifi --clean
python3 scripts/debian-iso-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso
bash scripts/debian-build-disk.sh --wifi --size-mb 3072
python3 scripts/debian-disk-test.py --wifi --image artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
```
