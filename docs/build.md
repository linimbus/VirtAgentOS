# 构建、部署与安装指南（Debian 13.8 Trixie）

VirtAgentOS 当前仅保留 Debian 13.8 (Trixie) 构建代码与脚本；详细 Debian 构建、apt 更新与验证说明见 [`debian.md`](debian.md)。

## 1. 宿主机依赖

Ubuntu/WSL2 或 Debian 主机：

```bash
sudo bash scripts/setup-host.sh
```

主要工具：`mmdebstrap`、`squashfs-tools`、`xorriso`、`isolinux`/`syslinux-common`、`dosfstools`、`mtools`、`grub-efi-amd64-bin`、`grub-pc-bin`、`dpkg-dev`、`apt-utils`、`qemu-system-x86`、`ovmf`、`libvirt`。Go 使用 `/usr/local/go`（见 `vendor/sources/` 归档）。

## 2. 一键构建 Debian ISO / qcow2

```bash
cd /root/workspace/VirtAgentOS

# 标准版（无 WiFi）：构建 Debian Live ISO、.deb、本地 APT 仓库
bash scripts/debian-build.sh --clean
# 或 make debian-iso
# 产物：
#   artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
#   artifacts/debian/virtagentos_0.1.0_amd64.deb
#   artifacts/debian/apt-repo/

# 标准版持久化 Debian qcow2 磁盘镜像
bash scripts/debian-build-disk.sh --size-mb 3072
# 产物：artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2

# 独立 WiFi 版（含主流 WiFi 固件/工具链，单独目录发布）
bash scripts/debian-build.sh --wifi --clean
# 或 make debian-wifi-iso
# 产物：
#   artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso
#   artifacts/debian-wifi/virtagentos_0.1.0_amd64.deb
#   artifacts/debian-wifi/apt-repo/
bash scripts/debian-build-disk.sh --wifi --size-mb 3072
# 产物：artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2
```

`scripts/debian-build.sh` 步骤：构建静态 Go 二进制（`virtagentd`/`virtagent`/`virtagent-fetch`）→ 打包 `.deb`（含 systemd unit、配置、安装器 `/usr/sbin/virtagent-install`、更新脚本）→ 生成对应变体的 APT 仓库 → `mmdebstrap` 构建 Debian 13 Trixie rootfs（标准版使用 `debian/packages.txt`，含 `network-manager`、`whiptail`（Debian 安装器风格 TUI 依赖）、`ovmf`（UEFI 虚拟机固件）与 `genisoimage`（cloud-init seed ISO 生成）；WiFi 版通过 `--wifi` 额外合并 `debian/packages-wifi.txt`，加入主流 WiFi 固件 `firmware-iwlwifi`/`firmware-atheros`/`firmware-realtek`/`firmware-brcm80211`/`firmware-mediatek`/`firmware-misc-nonfree`/`firmware-libertas`/`firmware-ti-connectivity`/`firmware-zd1211`/`atmel-firmware` 与 `wireless-regdb`/`wpasupplicant`/`iw`/`rfkill`）→ chroot 定制（含安全裁剪，`/etc/dpkg/dpkg.cfg.d/99-virtagentos-trim` 持久 `path-exclude` 文档/man/locale/未使用 QEMU 与 GRUB 非运行时文件；NetworkManager 配置并屏蔽 systemd-networkd；Live ISO tty1 自动安装向导服务与 `getty@tty1` 的 `boot=live` 条件 drop-in）并生成 squashfs + BIOS/UEFI 双引导 hybrid ISO。UEFI ESP GPT 修正在 `debian/patch-gpt-esp.py`。两版构建目录分别为 `build/debian/` 与 `build/debian-wifi/`，互不覆盖。

构建日志：`logs/debian-build.log` / `logs/debian-build-wifi.log`、`logs/debian-mmdebstrap.log`、`logs/debian-customize.log`、`logs/debian-xorriso.log`、`logs/debian-build-disk.log` / `logs/debian-build-disk-wifi.log`、`logs/debian-disk-grub.log`。

## 3. Debian Live ISO 引导式安装到磁盘

启动 Live ISO（BIOS/UEFI）后，**tty1 自动进入 VirtAgentOS 全英文 Debian 安装器风格全屏 TUI 安装向导**（whiptail/newt，界面/提示/错误/`--help` 均为英文，控制台分辨率 `1024x768`）；串口 ttyS0 仍可用 `root / virtagent` 登录并手动执行 `virtagent-install`（TUI 自动适配 80x24 终端；安装后的系统恢复 tty1 普通 getty 登录）。

向导流程（全部为 TUI 菜单/输入框/确认框/进度条）：选择目标磁盘 → 选择 BIOS/UEFI 与 MBR/GPT → 自动分区（自定义根/数据分区大小、文件系统、swap、ESP）或手动分区/复用已有分区（菜单可直接运行 `parted`/`fdisk`/`gdisk`/`sfdisk`）→ 选择主网卡并逐网卡配置 DHCP/静态 IP/网关/DNS（也可选“不配置”）→ `ping github.com` 连通性检查；ping 通后可选查询 root SSH 公钥（GitHub/GitLab/Gitee/Codeberg 用户名或自定义 URL，校验并去重后写入目标系统 `/root/.ssh/authorized_keys`）→ 隐藏输入并二次确认 root 密码 → 摘要对话框并用 `Install`/`Cancel` 按钮确认 → 安装进度百分比对话框 → 完成后（`Installation complete.`）**默认自动重启**进入已安装系统（提示 `Rebooting into the installed system in 2 seconds...`；`--no-reboot` 可关闭自动重启留在 Live 环境）。分区大小输入必须带 `G`/`M` 单位（如 `4G`、`512M`）；裸数字或过小值会弹出 `Invalid partition size` 对话框提示并重新询问，不会退出安装。非交互 `--yes` 与旧管道模式保持纯文本输出与 `Type yes to continue:` 确认。

```bash
# 交互向导（tty1 自动启动，也可在串口/终端手动运行；Debian 安装器风格全屏 TUI）
virtagent-install

# 兼容旧用法（管道/非 TTY）：确认 yes 后按默认单分区 ext4 安装（未指定密码时保留镜像默认 root/virtagent）
echo yes | virtagent-install /dev/vda

# 非交互自定义分区 + root 密码 + 主网卡 + 多网卡（ens3 DHCP，ens4 静态且为主网卡）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 4G --root-fs ext4 --data-size rest --data-fs xfs \
  --primary-nic ens4 \
  --net ens3:dhcp --net 'ens4:static,192.168.10.50/24,192.168.10.1,223.5.5.5;1.1.1.1' \
  --root-password 'ChangeMe123'

# 通过文件提供 root 密码（安装完成默认自动重启；--no-reboot 可关闭自动重启）
printf '%s\n' 'ChangeMe123' > /run/root-pass
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 4G --root-fs ext4 --data-size rest --data-fs xfs \
  --root-password-file /run/root-pass

# UEFI/GPT：自动创建 64M ESP；根 btrfs + 数据 vfat + swap
virtagent-install --yes --disk /dev/vda --boot uefi --layout gpt \
  --root-size 4G --root-fs btrfs --data-size rest --data-fs vfat --swap-size 1G \
  --root-password 'ChangeMe123'

# 复用 parted/sfdisk/fdisk/gdisk 已分好的分区（仍会格式化所选分区）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --existing-root /dev/vda1 --existing-data /dev/vda2 --root-fs ext4 --data-fs xfs \
  --root-password 'ChangeMe123'
```

- 根分区支持 `ext4`/`xfs`/`btrfs`；数据分区支持 `ext4`/`xfs`/`btrfs`/`vfat`；可选 `--swap-size`、`--hostname`。root 账号固定为 `root`；交互向导隐藏输入并二次确认新密码，非交互用 `--root-password` 或 `--root-password-file`（取首行，不能同时使用，不能为空或包含冒号）；未提供时保留镜像默认 `virtagent`。
- root SSH 公钥：交互向导在网络配置后检查 `ping github.com`，ping 通时提供 GitHub/GitLab/Gitee/Codeberg 用户名或自定义 URL 查询，校验公钥格式并去重写入 `/root/.ssh/authorized_keys`（0700/0600）；非交互使用可重复的 `--ssh-key-source github:USER|gitlab:USER|gitee:USER|codeberg:USER|url:https://...`（`http://` 自定义 URL 可用但会告警；显式请求公钥时 ping 不通会中止安装）。
- 安装器将 `/etc/fstab` 以 UUID 写入根分区、`/data`、`/boot/efi`、swap；在 chroot 中设置 root 密码并安装 GRUB（BIOS `i386-pc` 或 UEFI `x86_64-efi` + 可移除 `EFI/BOOT/BOOTX64.EFI`），引导菜单使用 `root=UUID=...` 与 initrd。
- 网卡：检测物理以太网卡；交互模式先选择主网卡，再逐网卡询问 DHCP、静态 IPv4/CIDR（网关/DNS 可选）或不配置；非交互用 `--net <网卡>:dhcp|none|static,<IP/CIDR>[,<网关>[,<DNS1;DNS2>]]`（可重复，未指定网卡默认 DHCP）和 `--primary-nic IFACE`。Debian 目标写入 NetworkManager 每网卡 `/etc/NetworkManager/system-connections/10-<网卡>.nmconnection`（DHCP/静态地址/网关/DNS、`route-metric=100/200`），并使用 NetworkManager（`nmcli`/`nmtui` 可用；systemd-networkd 已禁用屏蔽）；主网卡写入 `/etc/virtagentos/primary-nic` 并使用优先路由 metric（主网卡 100、其余 200）。
- 安装完成后默认**自动重启**并从目标磁盘启动（`--no-reboot` 可关闭自动重启留在 Live 环境），服务由 systemd 管理：`virtagentd.service`、`libvirtd.service`、`ssh.service`、`NetworkManager.service`、`systemd-resolved.service`；使用安装时设置的 `root` 密码登录，Web 控制台默认 `admin / virtagent123`。

## 4. WSL 开发部署

```bash
make build-go
bash scripts/dev-deploy.sh    # 部署到 /usr/local/bin 并注册 virtagentd.service
```

部署脚本会创建 `/data` 与 `/var/lib/virtagentos` 运行目录，并把 `VIRTAGENT_UPDATE_ROOT` 指向 `/var/lib/virtagentos/update-root` 沙箱（仅开发环境），配置文件来自 `debian/virtagentos.conf`。

## 5. 配置项

配置文件：目标系统 `/etc/virtagentos/virtagentos.conf`（Debian 包内模板 `debian/virtagentos.conf`）。

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `VIRTAGENT_LISTEN` | `0.0.0.0:8080` | Web/API 监听地址 |
| `VIRTAGENT_DATA_DIR` | `/var/lib/virtagentos` | 运行时数据根目录 |
| `VIRTAGENT_FILE_ROOT` | `/data` | Web 文件管理受管根目录（硬性限制在该目录内；ISO 也存放于此） |
| `VIRTAGENT_LIBVIRT_SOCKET` | `/var/run/libvirt/libvirt-sock` | libvirt Unix socket |
| `VIRTAGENT_BRIDGE` / `VIRTAGENT_BRIDGE_CIDR` | `va-br0` / `192.168.200.1/24` | 默认管理网桥 |
| `VIRTAGENT_ADMIN_USER` / `VIRTAGENT_ADMIN_PASSWORD` | `admin` / `virtagent123` | 首次启动创建管理员 |
| `VIRTAGENT_ACCEL` | `auto` | `auto`/`kvm`/`tcg` |
| `VIRTAGENT_PCI_SYSFS` | `/sys/bus/pci/devices` | PCI/PCIe 直通设备扫描路径（测试可指向 fixture 目录） |
| `VIRTAGENT_VFIO_DEVICE` | `/dev/vfio/vfio` | VFIO 设备节点（用于显示 VFIO 可用状态） |
| `VIRTAGENT_VNC_LISTEN` | `127.0.0.1` | 虚拟机 VNC 后端监听（回环） |
| `VIRTAGENT_VNC_SHARE_LISTEN` | `0.0.0.0` | 外部 VNC 开放链接监听地址 |
| `VIRTAGENT_VNC_TLS_CERT` / `VIRTAGENT_VNC_TLS_KEY` | 空（自动生成） | 可选自定义 TLS 证书/私钥 |
| `VIRTAGENT_SCRIPTS_DIR` | `/usr/libexec/virtagentos` | tap/更新脚本目录 |
| `VIRTAGENT_UPDATE_ROOT` | `/` | 更新脚本作用的根目录（开发部署设为沙箱） |
| `VIRTAGENT_UPDATE_SOURCE` | 空 | 初始默认更新源 URL |
| `VIRTAGENT_UPDATE_SCRIPT` | `/usr/libexec/virtagentos/virtagent-update` | zip 更新脚本路径 |
| `VIRTAGENT_SYNC_SECONDS` | `2` | 状态同步/崩溃检测周期 |
| `VIRTAGENT_MONITOR_ENABLED` | `true` | 是否将系统资源采样写入 SQLite（为 false 时仍可实时查看快照） |
| `VIRTAGENT_MONITOR_INTERVAL` | `5` | 资源监控采样/记录间隔秒数（1–3600） |
| `VIRTAGENT_MONITOR_RETENTION_DAYS` | `7` | SQLite 监控指标/配置快照保留天数（1–3650） |
| `VIRTAGENT_MONITOR_DB` | `<dataDir>/monitor.db` | SQLite 监控数据库路径（默认 `/var/lib/virtagentos/monitor.db`） |
| `VIRTAGENT_MONITOR_PROC` / `VIRTAGENT_MONITOR_SYS` | `/proc` / `/sys` | `/proc` 与 `/sys` 根路径（测试可指向 fixture 目录；正常运行时无需配置） |

## 6. 系统更新

- Debian 默认更新方式为 **apt**：`/etc/apt/sources.list` 配置 Debian `trixie` / `trixie-updates` / `trixie-security`，`/etc/apt/sources.list.d/virtagentos.list` 指向本地 `file:/opt/virtagentos/apt`（可用 `--apt-repo-url` 改为 HTTP/HTTPS 仓库），并启用 `unattended-upgrades`/apt-daily 定时器。
- Web“系统更新”页与 `/api/v1/system/update/*`（`index.json` + zip 包：`manifest.json` + `rootfs.tar.gz`）及 `/usr/libexec/virtagentos/virtagent-update` 脚本仍保留；启用 HTTPS 下载的静态辅助工具为 `/usr/bin/virtagent-fetch`。仓库不再提供独立 rootfs zip 更新包构建脚本，Debian 场景优先使用 apt。

## 7. 自动化验证

```bash
# API/CLI 端到端（需先 dev-deploy；当前 285 项）
bash scripts/verify-e2e.sh | tee artifacts/verification-e2e.log

# Web 控制台（Windows Node + Edge；可设置 VIRTAGENT_WEB 指向 WSL IP）
"/mnt/c/Program Files/nodejs/node.exe" scripts/web-ui-smoke.mjs

# Debian 标准版 ISO（BIOS + UEFI + tty1 安装向导 + 断言不包含 WiFi + 监控 SQLite + 1024x768/whiptail；当前 36 项）
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso

# Debian WiFi 版 ISO（BIOS + UEFI + 断言包含 WiFi 固件/模块/工具 + 监控 SQLite + 1024x768/whiptail；当前 36 项）
python3 scripts/debian-iso-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso

# 持久化 qcow2（标准版 / WiFi 版；当前各 30 项）
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2
python3 scripts/debian-disk-test.py --wifi --image artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2

# 自定义分区/文件系统/root 密码/主网卡/多网卡安装并回启（标准版；WiFi 版加 --wifi 并使用 WiFi ISO）
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G

# 交互式 TUI 安装向导端到端验证（自动分区 41 项；加 --manual 验证手动分区复用 44 项）
python3 scripts/install-wizard-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
python3 scripts/install-wizard-test.py --manual --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
```

> QEMU TCG 下偶发内核 `Oops: int3`/panic，重试启动即可；测试脚本已使用单 vCPU 降低 TCG 竞争。
