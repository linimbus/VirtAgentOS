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

# 构建 Debian Live ISO、.deb、本地 APT 仓库
bash scripts/debian-build.sh --clean
# 或 make debian-iso
# 产物：
#   artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
#   artifacts/debian/virtagentos_0.1.0_amd64.deb
#   artifacts/debian/apt-repo/

# 构建持久化 Debian qcow2 磁盘镜像
bash scripts/debian-build-disk.sh --size-mb 3072
# 产物：artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2
```

`scripts/debian-build.sh` 步骤：构建静态 Go 二进制（`virtagentd`/`virtagent`/`virtagent-fetch`）→ 打包 `.deb`（含 systemd unit、配置、安装器 `/usr/sbin/virtagent-install`、更新脚本）→ 生成 APT 仓库 → `mmdebstrap` 构建 Debian 13 Trixie rootfs → chroot 定制并生成 squashfs + BIOS/UEFI 双引导 hybrid ISO。UEFI ESP GPT 修正在 `debian/patch-gpt-esp.py`。

构建日志：`logs/debian-build.log`、`logs/debian-mmdebstrap.log`、`logs/debian-customize.log`、`logs/debian-xorriso.log`、`logs/debian-build-disk.log`、`logs/debian-disk-grub.log`。

## 3. Debian Live ISO 安装到磁盘

启动 Live ISO（BIOS/UEFI）后以 `root / virtagent` 登录，执行 `virtagent-install`：

```bash
# 交互向导（磁盘/引导模式/根与数据分区大小/文件系统/逐网卡网络配置）
virtagent-install

# 兼容旧用法：确认 yes 后按默认单分区 ext4 安装
virtagent-install /dev/vda

# 非交互自定义分区：根 ext4 + 独立 /data xfs + 多网卡（eth0 DHCP，eth1 静态）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 4G --root-fs ext4 --data-size rest --data-fs xfs \
  --net eth0:dhcp --net 'eth1:static,192.168.10.50/24,192.168.10.1,223.5.5.5;1.1.1.1'

# UEFI/GPT：自动创建 64M ESP；根 btrfs + 数据 vfat + swap
virtagent-install --yes --disk /dev/vda --boot uefi --layout gpt \
  --root-size 4G --root-fs btrfs --data-size rest --data-fs vfat --swap-size 1G

# 复用 parted/sfdisk/fdisk/gdisk 已分好的分区（仍会格式化所选分区）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --existing-root /dev/vda1 --existing-data /dev/vda2 --root-fs ext4 --data-fs xfs
```

- 根分区支持 `ext4`/`xfs`/`btrfs`；数据分区支持 `ext4`/`xfs`/`btrfs`/`vfat`；可选 `--swap-size`、`--hostname`。
- 安装器将 `/etc/fstab` 以 UUID 写入根分区、`/data`、`/boot/efi`、swap；在 chroot 中安装 GRUB（BIOS `i386-pc` 或 UEFI `x86_64-efi` + 可移除 `EFI/BOOT/BOOTX64.EFI`），引导菜单使用 `root=UUID=...` 与 initrd。
- 网卡：检测物理以太网卡；交互模式逐网卡询问 DHCP 或静态 IPv4/CIDR（网关/DNS 可选）；非交互用 `--net <网卡>:dhcp|none|static,<IP/CIDR>[,<网关>[,<DNS1;DNS2>]]`（可重复，未指定网卡默认 DHCP）；Debian 目标写入 `systemd-networkd` 每网卡 `/etc/systemd/network/10-<网卡>.network` 并移除默认通配 `20-wired.network`。
- 安装完成后从目标磁盘启动，服务由 systemd 管理：`virtagentd.service`、`libvirtd.service`、`ssh.service`、`systemd-networkd.service`、`systemd-resolved.service`。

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
| `VIRTAGENT_VNC_LISTEN` | `127.0.0.1` | 虚拟机 VNC 后端监听（回环） |
| `VIRTAGENT_VNC_SHARE_LISTEN` | `0.0.0.0` | 外部 VNC 开放链接监听地址 |
| `VIRTAGENT_VNC_TLS_CERT` / `VIRTAGENT_VNC_TLS_KEY` | 空（自动生成） | 可选自定义 TLS 证书/私钥 |
| `VIRTAGENT_SCRIPTS_DIR` | `/usr/libexec/virtagentos` | tap/更新脚本目录 |
| `VIRTAGENT_UPDATE_ROOT` | `/` | 更新脚本作用的根目录（开发部署设为沙箱） |
| `VIRTAGENT_UPDATE_SOURCE` | 空 | 初始默认更新源 URL |
| `VIRTAGENT_UPDATE_SCRIPT` | `/usr/libexec/virtagentos/virtagent-update` | zip 更新脚本路径 |
| `VIRTAGENT_SYNC_SECONDS` | `2` | 状态同步/崩溃检测周期 |

## 6. 系统更新

- Debian 默认更新方式为 **apt**：`/etc/apt/sources.list` 配置 Debian `trixie` / `trixie-updates` / `trixie-security`，`/etc/apt/sources.list.d/virtagentos.list` 指向本地 `file:/opt/virtagentos/apt`（可用 `--apt-repo-url` 改为 HTTP/HTTPS 仓库），并启用 `unattended-upgrades`/apt-daily 定时器。
- Web“系统更新”页与 `/api/v1/system/update/*`（`index.json` + zip 包：`manifest.json` + `rootfs.tar.gz`）及 `/usr/libexec/virtagentos/virtagent-update` 脚本仍保留；启用 HTTPS 下载的静态辅助工具为 `/usr/bin/virtagent-fetch`。仓库不再提供独立 rootfs zip 更新包构建脚本，Debian 场景优先使用 apt。

## 7. 自动化验证

```bash
# API/CLI 端到端（需先 dev-deploy；当前 257 项）
bash scripts/verify-e2e.sh | tee artifacts/verification-e2e.log

# Web 控制台（Windows Node + Edge；可设置 VIRTAGENT_WEB 指向 WSL IP）
"/mnt/c/Program Files/nodejs/node.exe" scripts/web-ui-smoke.mjs

# Debian ISO（BIOS + UEFI；当前 28 项）
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso

# 持久化 qcow2（BIOS + UEFI + apt 持久化；当前 26 项）
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2

# 自定义分区/文件系统/多网卡安装并回启（--multi-nic 测试 DHCP + 静态 IP/DNS）
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
```

> QEMU TCG 下偶发内核 `Oops: int3`/panic，重试启动即可；测试脚本已使用单 vCPU 降低 TCG 竞争。
