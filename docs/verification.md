# 验证记录（Debian 13.8 系统）

## 1. 验证环境

| 项 | 值 |
|---|---|
| 日期 | 2026-12-28 |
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

结果：**263 / 263 通过**（完整日志：`artifacts/verification-e2e.log`）。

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
| 任务/事件/审计/健康 | `/tasks`、`/events`、`/audit`、`/health` 返回预期内容 | PASS |
| 错误处理 | 缺失 VM 错误、非法 VM 名称拒绝 | PASS |

## 3. Web 控制台验证（`scripts/web-ui-smoke.mjs`，Windows Edge Headless + CDP）

结果：**54 / 54 通过**（页面截图：`artifacts/web-ui-smoke*.png`；完整日志：`artifacts/verification-web.log`；在线更新 UI 验证使用 `scripts/update-fixture-server.py` 提供测试更新源；Windows Edge 通过 `VIRTAGENT_WEB=http://<WSL-IP>:8080` 访问 WSL 开发服务，避免与宿主机 8080 Hyper-V/portproxy 冲突）。

| 验证内容 | 结果 |
|---|---|
| 登录页渲染、登录成功跳转 `#/vms`、虚拟机列表页渲染 | PASS |
| 创建表单包含“首次启动 ISO 镜像”选择器（列出 `/data` 下 `.iso`）、PCIe 直通设备选择器与 IOMMU/VFIO 状态；通过 Web 表单创建 VM 并跳转详情页 | PASS |
| 启动后状态更新为运行中；“刷新截图”自动加载 PNG 预览（`naturalWidth > 0`） | PASS |
| 打开 VNC 模态框；RFB 3.8 握手、FramebufferUpdate、canvas 非全黑像素；CDP 发送鼠标/键盘事件后代理统计增长且会话保持；关闭模态框释放会话；无未捕获 JS 异常 | PASS |
| “VNC 开放链接”卡片默认关闭、预填下一个可用端口、表单输入经过 3 秒自动刷新不被覆盖；通过 UI 启用密码 + TLS 后显示“监听中”、`vnc://` 地址与 `SHA256:` 指纹；外部端口返回原生 `RFB 003.008` 横幅；密码不回显；强制停止后显示“虚拟机未运行”；删除 VM 后返回列表 | PASS |
| 镜像管理页渲染；文件管理页渲染上传/新建目录控件与列表，并显示当前目录所在磁盘使用率进度条/百分比/已用-总计-可用详情；通过 UI 新建目录并显示、清理成功；网络页显示 `va-br0`；任务中心列出 `vm.create`；系统状态页显示 libvirt 健康 | PASS |
| 系统更新页渲染版本信息、更新源表单与版本列表；非法源地址报错；保存测试源后列出 0.3.0/0.2.0/0.1.0；UI 升级到 0.2.0 显示成功+重启提示；本地备份回退到 0.1.0；冲突 0.3.0 失败自动回滚并显示错误；更新历史列出 apply/rollback/failed；无未捕获 JS 异常 | PASS |

## 4. Debian 13.8 (Trixie) ISO、持久磁盘与安装验证

构建产物（两套独立发布）：

**标准版（无 WiFi 固件/工具，`artifacts/debian/`）**

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` | 368,050,176 字节（约 351 MiB） | `7cbb998fdb2c03f69dc2b423372a0ceabbeee95158bbc7be38efe0b1fc1e695f` |
| `artifacts/debian/virtagentos_0.1.0_amd64.deb` | 5,308,904 字节 | `4c9082324aafcc65a9595fe1c415b19d940ff2f2a5e91bbb45f0c7b91710ef52` |
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` | 332,935,168 字节（约 318 MiB） | `4aec5d2a495803db7ec274422076a35500e7adaf465f56feb2fc50de3d3817dd` |

**WiFi 版（独立发布，含主流 WiFi 固件/工具链，`artifacts/debian-wifi/`）**

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso` | 530,579,456 字节（约 506 MiB） | `99d733670b3644a6d82c27cae8486697a742ebe782916e2486e2d8fa41e15655` |
| `artifacts/debian-wifi/virtagentos_0.1.0_amd64.deb` | 5,308,904 字节 | `c30674fd6b915c7de501fb75c7a1ca966edb94c0d0edf1e864f741d86b4f42df` |
| `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2` | 500,507,136 字节（约 477 MiB） | `60f0be487b64e0a154633aada228a19c89629c926cc1feefefde100bb15f6202` |

- 基础系统：Debian 13.8 Trixie amd64 最小 rootfs（`mmdebstrap --variant=minbase`，内核 `6.12.117+deb13-amd64`，systemd，libvirt 11.3.0 + QEMU 10.x）；标准版与 WiFi 版分别独立 `mmdebstrap --clean` 构建，各自拥有独立 ISO、`.deb`、APT 仓库、qcow2、校验文件与 manifest；两版均包含 `network-manager`（`NetworkManager`/`nmcli`/`nmtui`），systemd-networkd 已禁用并屏蔽，保留 `systemd-resolved` 提供 DNS；安装器写入 NetworkManager `.nmconnection` 配置（静态/DHCP + route-metric），安装完成默认自动重启
- WiFi 驱动/固件（仅 WiFi 版）：通过 `debian/packages-wifi.txt` 集成 `firmware-iwlwifi`（Intel）、`firmware-atheros`（Qualcomm Atheros）、`firmware-realtek`、`firmware-brcm80211`（Broadcom/Cypress）、`firmware-mediatek`（MediaTek/Ralink）、`firmware-misc-nonfree`、`firmware-libertas`（Marvell）、`firmware-ti-connectivity`、`firmware-zd1211`、`atmel-firmware` 以及 `wireless-regdb`、`wpasupplicant`（`wpa_supplicant`/`wpa_cli`）、`iw`、`rfkill`；内核 6.12 LTS 自带 iwlwifi/ath/rtw/mt76/brcmfmac 等无线模块。标准版不安装以上 WiFi 固件包与工具（保留 NetworkManager/nmcli）并验证其缺失；WiFi 版验证固件文件、内核模块与工具存在可用
- 引导：BIOS/isolinux + UEFI/GRUB2 2.12（El Torito BIOS/UEFI + isohybrid MBR + GPT EFI System Partition，`debian/patch-gpt-esp.py` 修正）
- 更新：`/etc/apt/sources.list` 配置 `trixie` / `trixie-updates` / `trixie-security`；`/etc/apt/sources.list.d/virtagentos.list` 指向本地 `file:/opt/virtagentos/apt` 仓库，`unattended-upgrades`/apt-daily 定时器已启用
- 文件目录：`/data` 在 rootfs 中创建；Web 文件管理仅允许访问 `/data`；AppArmor libvirt 本地规则放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper
- 安全裁剪：`debian/install-in-rootfs.sh` 删除文档/man/info/lintian/bash-completion/locale、未使用的 `qemu-system-i386`/`qemu-system-x86_64-microvm`、非 x86 QEMU 固件、`hwdb.d` 源文件及 GRUB monolithic EFI 镜像，并通过 `/etc/dpkg/dpkg.cfg.d/99-virtagentos-trim` 的 `path-exclude` 持久排除，避免后续 apt/dpkg 升级重新装回。标准版 ISO 约 **351 MiB**（rootfs 解压 621 MiB，qcow2 约 318 MiB）；WiFi 版 ISO 约 **506 MiB**（rootfs 约 943 MiB，qcow2 约 477 MiB）；两版均验证 `apt-get update`、`apt-get install --reinstall virtagentos`、持续性磁盘重启、BIOS/UEFI 自定义安装、交互向导（含自动重启）与各自的 WiFi 缺失/就绪断言

### 4.1 Live ISO 验证（`scripts/debian-iso-test.py`）

结果：标准版 **32 / 32 通过**（BIOS 16 项 + UEFI/OVMF 16 项，含不包含 WiFi 固件/工具断言；日志 `artifacts/verification-debian-iso.log`）；WiFi 版 **32 / 32 通过**（BIOS 16 项 + UEFI/OVMF 16 项，含 WiFi 固件/模块/工具存在断言；日志 `artifacts/verification-debian-iso-wifi.log`）。

- 两种模式均验证：登录、Debian 13 用户态、Linux 6.12 LTS、systemd 服务（`virtagentd`/`libvirtd`/`ssh`/`NetworkManager`/`systemd-resolved`）全部 active、无 failed unit、health API ok、`.deb` 已安装、`apt-get update` 成功、`apt-cache policy` 识别 VirtAgentOS 本地仓库、`apt-get install --reinstall virtagentos` 成功、CLI 登录与 `vm list` 正常
- `/data`、自定义分区安装器 `/usr/sbin/virtagent-install`、磁盘/文件系统工具（`sfdisk`、`parted`、`sgdisk`、`gdisk`、`fdisk`、`mkfs.ext4`、`mkfs.xfs`、`mkfs.btrfs`、`mkfs.vfat`、`lsblk`、`blkid`、`wipefs`、`grub-install`）与 `nmcli` 均就绪
- 标准版断言不包含 WiFi 固件包、`/lib/firmware/iwlwifi-*.ucode` 与 `wpa_supplicant`/`wpa_cli`/`iw`/`rfkill`（但包含 NetworkManager/nmcli）；WiFi 版断言全部固件包 `install ok installed`，`/lib/firmware/iwlwifi-*.ucode`、`ath10k`/`ath11k`/`ath12k`、`rtw88`/`rtw89`/`rtlwifi`、`mediatek`、`brcm`、`mrvl`、`regulatory.db` 等固件文件存在，`wpa_supplicant`/`wpa_cli`/`iw`/`rfkill` 可执行，`modinfo iwlwifi`/`mt7921e`/`ath11k_pci`/`rtw89_pci`/`brcmfmac` 均可识别内核模块；两版均断言 `ping`/`curl` 与安装器 `--ssh-key-source` 帮助就绪
- Live ISO 启动后 `virtagent-install-tty1.service` 为 active，`getty@tty1.service` 因 `ConditionKernelCommandLine=!boot=live` 被抑制（`ConditionResult=no`、inactive）；串口 ttyS0 保持可用登录
- Live 系统内 Web 文件管理 API：上传、下载内容、路径穿越 `..%2Fetc` 返回 400、删除清理均正常
- Live/安装工具包含 `iputils-ping`（`ping`）、`curl`、`ca-certificates`、`openssh-server`，安装器 `--help` 包含 `--ssh-key-source`，支持网卡配置后的 `ping github.com` 连通性检查与 SSH 公钥查询

### 4.2 持久化磁盘验证（`scripts/debian-disk-test.py`）

结果：标准版 **28 / 28 通过**（日志 `artifacts/verification-debian-disk.log`）；WiFi 版 **28 / 28 通过**（日志 `artifacts/verification-debian-disk-wifi.log`）。两版 BIOS 与 UEFI 均从 qcow2 启动并登录；Debian 13 + Linux 6.12 LTS；systemd 服务（含 `NetworkManager`）全 active/无 failed；health API ok；`apt-get update`、`apt-cache policy`、`apt-get install --reinstall virtagentos` 成功；标准版两种模式均验证包含 NetworkManager/nmcli 且不包含 WiFi 固件/工具，WiFi 版两种模式均验证主流 WiFi 固件包/固件文件/内核模块（iwlwifi、mt7921e、ath11k_pci、rtw89_pci、brcmfmac）与 `wpa_supplicant`/`iw`/`rfkill` 工具就绪；UEFI 写入标记文件并重启同一磁盘后标记文件、`/var/lib/apt/lists` 与 `virtagentos` 安装状态均持久保留；测试使用临时副本，发布 qcow2 哈希前后一致。

### 4.3 自定义分区/文件系统、root 密码与多网卡安装验证（`scripts/install-test.py`）

- **标准版 BIOS/MBR**：根分区 ext4 3 GiB + 独立 `/data` xfs，双网卡 `ens3` DHCP + `ens4` 静态 `10.20.30.40/24`（网关 `10.20.30.1`、DNS `223.5.5.5;1.1.1.1`），显式指定 `ens4` 为主网卡并设置新 root 密码；非交互安装通过 `--ssh-key-source url:http://10.0.2.2:<port>/install-test.keys` 在 `ping github.com` 成功后拉取测试公钥；安装后从磁盘经 GRUB BIOS 启动，使用新 root 密码登录验证 `/` ext4、`/data` xfs、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID` 引导参数、`virtagentd` health API、`/data` 文件管理配置、`/root/.ssh` 与 `authorized_keys` 权限 `0700`/`0600` 且恰好包含 1 条拉取公钥、NetworkManager 服务 active + `nmcli` 可用、安装后系统不包含 WiFi 固件/工具、`/etc/virtagentos/primary-nic` 持久化、`/etc/NetworkManager/system-connections/10-<网卡>.nmconnection` 每网卡 profile 与运行态双网卡 DHCP/静态 IP/DNS、主网卡 `route-metric=100`/备用 DHCP `route-metric=200` 且默认路由优先主网卡：**28 / 28 PASS**（日志 `artifacts/verification-install-debian-bios.log`）。
- **标准版 UEFI/GPT**：64 MiB ESP + 根分区 btrfs 3 GiB + 独立 `/data` vfat，单网卡主网卡配置并设置新 root 密码，同时通过 `--ssh-key-source` 拉取公钥；安装后经 UEFI/OVMF + GRUB 启动并以新 root 密码登录，验证 ESP 引导、btrfs/vfat 挂载、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID`、health API、文件管理配置、`/root/.ssh/authorized_keys` 权限与内容、NetworkManager/nmcli 就绪、安装后系统不包含 WiFi 固件/工具、`primary-nic` 持久化与每网卡 profile：**20 / 20 PASS**（日志 `artifacts/verification-install-debian-uefi.log`）。
- **WiFi 版 BIOS/MBR / UEFI/GPT**：使用 `--wifi` 基于 `artifacts/debian-wifi/...-wifi.iso` 重复上述两种安装流程，安装后系统验证包含 NetworkManager/nmcli、非交互拉取的 root SSH 公钥与主流 WiFi 固件/模块/工具：BIOS **28 / 28 PASS**（`artifacts/verification-install-debian-bios-wifi.log`）、UEFI **20 / 20 PASS**（`artifacts/verification-install-debian-uefi-wifi.log`）。

### 4.4 交互式安装向导验证（`scripts/install-wizard-test.py`）

结果：**31 / 31 通过**（日志 `artifacts/verification-install-debian-wizard.log`；串口交互日志 `logs/install-wizard-live.log`、`logs/install-wizard-installed.log`）。安装向导界面、提示、错误信息与 `--help` 全英文（ASCII），且 `--help` 文档包含 `--ssh-key-source`；测试还验证分区大小输入校验：根分区大小输入裸数字 `4` 时提示 `Please include a unit (G or M)` 并重新询问，随后输入 `3G` 成功。BIOS Live ISO（双 virtio 网卡 + 6G 空白磁盘）启动后验证 tty1 自动安装服务 active，然后在串口登录执行 `virtagent-install` 并逐项输入：目标磁盘编号、BIOS/MBR、自动分区、创建独立 `/data`（rest，xfs）、根分区 3G ext4、不创建 swap、选择第 2 张网卡 `ens4` 为主网卡并配置静态 `10.20.30.40/24`（网关 `10.20.30.1`、DNS `223.5.5.5;1.1.1.1`）、`ens3` DHCP；随后向导执行网络连通性检查并成功 `ping github.com`，展示包含 GitHub/GitLab/Gitee/Codeberg/自定义 URL 的公钥查询菜单；测试选择自定义 URL 指向测试机本地 fixture 服务（`http://10.0.2.2:<port>/wizard-test.keys`，文件含 1 条合法 ed25519 公钥和 1 条非法行），验证向导输出 `Added 1 SSH public key(s)` 且忽略非法行，摘要显示 `root SSH public keys: 1 key(s)` 与来源；选择 6 结束公钥查询后隐藏输入 root 密码并二次确认、摘要确认（根/数据/主网卡/密码已设置/公钥数量与来源，`Type yes to continue`）、输入 `yes` 安装完成（`Installation complete.`），随后**自动重启**（`Rebooting into the installed system in 2 seconds...`，QEMU 收到重启请求退出），无需人工确认。随后从安装磁盘经 GRUB BIOS 启动并以新 root 密码登录，验证 `/` ext4、`/data` xfs 独立分区、`/etc/virtagentos/primary-nic`、`/etc/NetworkManager/system-connections/10-ens4.nmconnection`（静态 IP/网关/DNS、`route-metric=100`）、`10-ens3.nmconnection`（DHCP、`route-metric=200`）、双网卡运行态地址、默认路由经主网卡 metric 100、`/data` 可写、已安装系统 NetworkManager 服务 active、`getty@tty1` active 且 `virtagent-install-tty1.service` 因非 `boot=live` 不启动，以及 `/root/.ssh` 与 `/root/.ssh/authorized_keys` 权限为 `0700`/`0600`、`authorized_keys` 恰好包含 1 条测试公钥且不包含 fixture 中的非法行。

手动分区路径验证（`python3 scripts/install-wizard-test.py --manual ...`，日志 `artifacts/verification-install-debian-wizard-manual.log`、`logs/install-wizard-manual-live.log`、`logs/install-wizard-manual-installed.log`）：**32 / 32 通过**。预先用 `sfdisk` 创建 `/dev/vda1`（可引导）与 `/dev/vda2` 后，向导选择“手动分区/复用已有分区”(2) → 菜单查看分区(5) → 使用当前分区继续(6) → 根分区 `1`、数据分区 `2`、不选 swap → 根 ext4 / 数据 xfs → 其余网络/主网卡/ping 检查/公钥查询/root 密码/确认/回启验证与自动分区一致并通过；确认 `--existing-root/--existing-data` 的核心手动复用流程与交互菜单可用。

### 4.5 Web 目录磁盘空间与 PCIe 直通功能验证

- **目录磁盘空间**：`FileService.DiskUsage` 单元测试验证根目录/子目录 `totalBytes/usedBytes/availableBytes/usagePercent` 及路径穿越/符号链接拒绝；E2E 验证 `/api/v1/files?path=` 响应包含 `diskUsage`、`GET /api/v1/files/usage` 返回磁盘空间、越界路径拒绝（全部通过）；Web 无头验证文件管理页显示进度条、百分比与已用/总计/可用详情。
- **最终产物构建验证**：包含上述两项新功能与安装向导公钥查询的新版标准版/WiFi 版 ISO 与 qcow2 重新干净构建后，已重跑 `debian-iso-test.py`（两版各 **32 / 32**）、`debian-disk-test.py`（两版各 **28 / 28**）、`install-wizard-test.py`（自动分区 **31 / 31**、手动分区复用 **32 / 32**）与 `install-test.py`（两版 BIOS **28 / 28**、UEFI **20 / 20**），并验证 `.deb` 内嵌二进制包含目录磁盘空间与 PCI 直通接口/前端代码。
- **PCIe 直通**：`PCIService` 单元测试使用临时 sysfs fixture 验证 GPU/网卡/NVMe 设备扫描、PCI 桥过滤、厂商/类别/驱动/IOMMU 组/boot_vga 解析、IOMMU/VFIO 状态、地址规范化/重复/不存在拒绝；`vmhost` 单元测试验证 `hostdev mode='subsystem' type='pci' managed='yes'` 多设备 XML；E2E 验证 `/pci` 需认证、返回设备列表与状态、`vm create --pci bogus` 拒绝非法地址；Web 无头验证创建表单 PCIe 直通选择区渲染。实际硬件直通启动需宿主机在 BIOS/内核开启 IOMMU（Intel VT-d/AMD-Vi）并启用 VFIO。

## 5. Go 单元测试与静态检查

```bash
cd backend
GOPROXY=off go test -mod=vendor ./...
GOPROXY=off go vet -mod=vendor ./...
```

`internal/service`（文件管理路径校验/符号链接防护/CRUD/ISO 校验/目录磁盘空间、PCI 设备扫描与地址校验/冲突输入）与 `internal/vmhost`（ISO cdrom-first XML 与 PCI hostdev XML）测试通过；`internal/util` 覆盖 PCI 地址解析与规范化。

## 6. 持续验证命令

```bash
# 重建 Go 二进制 + 部署到 WSL
make build-go
bash scripts/dev-deploy.sh

# API/CLI 端到端验证（263 项）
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
