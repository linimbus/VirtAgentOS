# VirtAgentOS Debian 13.8 (Trixie) 独立构建

> VirtAgentOS 当前以 Debian 13.8 (Trixie) 作为唯一系统构建：构建代码位于 `debian/` 与 `scripts/debian-*.sh`，系统更新优先使用 **apt**。

## 1. 产物与定位

| 产物 | 路径 |
|---|---|
| Debian Live hybrid ISO（BIOS + UEFI） | `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` |
| ISO 校验文件 | `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso.sha256` |
| 持久化 Debian 磁盘镜像（qcow2，BIOS + UEFI） | `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` |
| VirtAgentOS Debian 包 | `artifacts/debian/virtagentos_0.1.0_amd64.deb` |
| APT 仓库元数据（`Packages`/`Packages.gz`/`Release` + `.deb`） | `artifacts/debian/apt-repo/` |
| 构建清单 | `artifacts/debian/release-manifest.txt`、`artifacts/debian/disk-manifest.txt` |

- 基础系统：**Debian 13 (Trixie) amd64 最小化系统**（`mmdebstrap --variant=minbase` + 显式软件包列表）
- 内核：**Linux 6.12 LTS**（Debian `linux-image-amd64`，当前构建为 `6.12.117+deb13-amd64`）
- init：**systemd**
- 启动：**BIOS/isolinux + UEFI/GRUB2 2.12** 双引导；El Torito BIOS/UEFI + isohybrid MBR + GPT EFI System Partition（`C12A7328-F81F-11D2-BA4B-00A0C93EC93B`）
- 系统更新：**apt**（`trixie` / `trixie-updates` / `trixie-security` + 本地/远程 VirtAgentOS APT 仓库），并启用 `unattended-upgrades` 周期任务
- 默认账号：控制台 `root / virtagent`；Web/API `admin / virtagent123`
- 工作方式：Live 系统使用 Debian `live-boot`（squashfs + tmpfs overlay，启动后可按需 `apt update/upgrade`、创建/运行虚拟机；Live 运行期间的改动默认不持久化）
- 受管文件目录：`/data`（Debian `postinst` 与 rootfs 定制创建；Web 文件管理唯一可访问根目录，也可存放供创建 VM 首次启动的 ISO 镜像；AppArmor libvirt 本地规则放行 `/data/**` 读取）
- ISO 安装：`/usr/sbin/virtagent-install`（来自 `scripts/virtagent-install`，包含在 `.deb` 中）支持自定义分区（BIOS MBR/GPT、UEFI GPT + ESP）、独立 `/data` 数据分区、根分区 ext4/xfs/btrfs 与数据分区 ext4/xfs/btrfs/vfat、可选 swap、已有分区复用；ISO 额外内置 `parted`、`gdisk/sgdisk`、`fdisk`、`xfsprogs`、`btrfs-progs`、`dosfstools`、`wipefs` 等磁盘管理/文件系统工具，安装后使用 GRUB BIOS/UEFI 与 UUID fstab 启动并挂载

## 2. 构建依赖（WSL Ubuntu / Debian 主机）

```bash
sudo apt-get update
sudo apt-get install -y \
  mmdebstrap squashfs-tools xorriso \
  isolinux syslinux-common dosfstools mtools \
  grub-efi-amd64-bin grub-pc-bin dpkg-dev apt-utils gzip \
  qemu-system-x86 ovmf
```

说明：
- 需要能访问 Debian 镜像（默认 `http://mirrors.aliyun.com/debian`，可用 `--mirror` 覆盖）与 `debian-security` 镜像；
- 脚本内置 `debian/debian-archive-keyring.gpg`（Debian 13 签名密钥）；若构建机 `/usr/share/keyrings/debian-archive-keyring.gpg` 缺少 trixie 密钥会自动替换；
- 构建过程会运行 `make build-go` 重新生成共享的静态 Go 二进制（`artifacts/bin/`）。

## 3. 一键构建

```bash
cd /root/workspace/VirtAgentOS
bash scripts/debian-build.sh --clean
# 或
make debian-iso
```

脚本步骤（`scripts/debian-build.sh`）：

1. 构建静态 Go 二进制：`virtagentd`、`virtagent`、`virtagent-fetch`；
2. 生成 Debian 包 `virtagentos_<VERSION>_amd64.deb`（含 systemd unit、配置、更新脚本、AppArmor 本地规则、安装后配置脚本）；
3. 生成 APT 仓库目录 `artifacts/debian/apt-repo/`（`dpkg-scanpackages` + `apt-ftparchive`）；
4. 使用 `mmdebstrap` 从 Debian 13 Trixie 仓库构建最小 rootfs（软件包清单见 `debian/packages.txt`，安装 `linux-image-amd64`、`live-boot`、`libvirt-daemon-system`、`qemu-system-x86`、`apparmor`、`unattended-upgrades` 以及 `parted/gdisk/xfsprogs/btrfs-progs/dosfstools/fdisk/grub-efi-amd64-bin/grub-pc-bin/grub2-common` 等）；
5. 在 chroot 中安装 VirtAgentOS `.deb`（含 `/usr/bin/virtagentd`、`/usr/bin/virtagent`、`/usr/sbin/virtagent-install`、更新脚本与配置）并完成配置（systemd 服务、libvirt/qemu、AppArmor 放行 `/var/lib/virtagentos/**` 与 `/data/**`、networkd/resolved、root 密码、串口 getty、`/data` 目录、apt 源与本地仓库、initramfs 重建），生成 squashfs 与 hybrid ISO。

常用选项：

```bash
bash scripts/debian-build.sh --clean                 # 从头重建 rootfs（推荐可复现构建）
bash scripts/debian-build.sh                         # 复用 build/debian/rootfs（快速迭代）
bash scripts/debian-build.sh --clean --mirror http://mirrors.tuna.tsinghua.edu.cn/debian
bash scripts/debian-build.sh --clean --apt-repo-url http://192.168.1.10/virtagentos/debian
```

> `--apt-repo-url` 会写入镜像内 `/etc/apt/sources.list.d/virtagentos.list`，从 HTTP/HTTPS APT 仓库升级 VirtAgentOS；默认使用镜像内本地仓库 `file:/opt/virtagentos/apt`（离线可用）。
> `build/debian/` 为临时构建目录（已加入 `.gitignore`）；日志在 `logs/debian-*.log`。

## 4. 启动与使用

### QEMU UEFI 启动

```bash
qemu-system-x86_64 -m 2048 -smp 2 -accel tcg -cpu qemu64 \
  -bios /usr/share/ovmf/OVMF.fd \
  -cdrom artifacts/debian/virtagentos-debian-0.1.0-amd64.iso -boot d
```

### QEMU BIOS 启动

```bash
qemu-system-x86_64 -m 2048 -smp 2 -accel tcg -cpu qemu64 \
  -cdrom artifacts/debian/virtagentos-debian-0.1.0-amd64.iso -boot d
```

### 持久化磁盘镜像（推荐用于 apt 升级持久保存）

```bash
# 基于已构建的 Debian rootfs 生成 GPT 磁盘（1MiB BIOS boot + 64MiB ESP + ext4 root）
bash scripts/debian-build-disk.sh --size-mb 3072
# 产物：artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2

# UEFI 启动持久化磁盘
qemu-system-x86_64 -m 2048 -smp 2 -accel tcg -cpu qemu64 \
  -bios /usr/share/ovmf/OVMF.fd \
  -drive file=artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2,format=qcow2,if=virtio \
  -boot c

# BIOS 启动持久化磁盘（去掉 -bios 参数即可；GRUB i386-pc + MBR）
```

磁盘镜像特点：
- GPT 分区：BIOS boot 1 MiB、EFI System Partition 64 MiB（FAT32，`/boot/efi`，fstab 自动挂载）、ext4 根分区（`LABEL=virtagentos-root`，约 3 GiB）
- 同时安装 **BIOS GRUB i386-pc** 与 **UEFI GRUB x86_64-efi**（`/boot/grub/grub.cfg` 由 Debian `update-grub` 生成，`root=UUID=...`）
- 与 Live ISO 不同，磁盘上的 apt 升级、内核更新、`virtagentos` 包更新、`/etc` 配置、`/var/lib/virtagentos`（VM/镜像/认证）等全部持久保存；`apt-get update && apt-get upgrade` 可直接持续使用
- 运行 `scripts/debian-disk-test.py` 时会在临时副本上测试，不会修改 `artifacts/debian/` 中的发布镜像

也可以 `dd` 到 U 盘/磁盘以 UEFI 或 BIOS 方式启动 Live ISO（iso 为 isohybrid + GPT ESP）。

启动完成后：
- 串口/tty 登录：`root / virtagent`
- Web 控制台：`http://<IP>:8080`，默认管理员 `admin / virtagent123`
- systemd 服务：`virtagentd.service`、`libvirtd.service`、`ssh.service`、`systemd-networkd.service`、`systemd-resolved.service`
- 验证命令：
  ```bash
  uname -r                         # 6.12.x+deb13-amd64
  test -d /sys/firmware/efi && echo UEFI_OK || echo BIOS_MODE
  systemctl is-active virtagentd libvirtd ssh systemd-networkd systemd-resolved
  curl -s http://127.0.0.1:8080/api/v1/health
  virtagent --server http://127.0.0.1:8080 login -u admin -p virtagent123
  virtagent --server http://127.0.0.1:8080 vm list
  ```

### 从 Debian Live ISO 自定义安装到磁盘

启动 Live ISO（BIOS 或 UEFI/OVMF）并以 `root / virtagent` 登录后，可使用安装器：

```bash
# 交互向导
virtagent-install

# 非交互示例：BIOS/MBR，根 ext4 + 独立 /data xfs
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 3G --root-fs ext4 --data-size rest --data-fs xfs

# UEFI/GPT + ESP，根 btrfs + 数据 vfat，可选 swap
virtagent-install --yes --disk /dev/vda --boot uefi --layout gpt \
  --root-size 3G --root-fs btrfs --data-size rest --data-fs vfat --swap-size 1G
```

- 支持根分区 `ext4`/`xfs`/`btrfs`，数据分区 `ext4`/`xfs`/`btrfs`/`vfat`；使用 `--existing-root/--existing-data/--existing-efi` 可复用事先用 `parted`/`sgdisk`/`sfdisk`/`fdisk` 手工分好的分区。
- 多网卡网络：安装向导检测物理以太网卡并逐网卡询问使用 DHCP 自动获取或设置静态 IPv4/CIDR（可选网关、DNS）；非交互模式可传 `--net eth0:dhcp --net 'eth1:static,192.168.10.50/24,192.168.10.1,223.5.5.5;1.1.1.1'`（未指定网卡默认 DHCP，`--net ethX:none` 可跳过）；Debian 目标系统写入 `systemd-networkd` 的每网卡 `/etc/systemd/network/10-<网卡>.network`，移除默认通配 `20-wired.network`，重启后按配置自动获取 DHCP 或应用静态 IP/网关/DNS。
- 安装器复制完整 Debian rootfs（含版本化内核与 initramfs）、设置 UUID fstab、在 chroot 中安装 GRUB（BIOS `i386-pc` 或 UEFI `x86_64-efi` + `EFI/BOOT/BOOTX64.EFI`），生成的引导菜单带 `root=UUID=... rootfstype=...` 与 `initrd`。

### Debian 镜像组成

| 项 | 实现 |
|---|---|
| init | systemd `virtagentd.service` + `libvirtd.service` 等 |
| 内核 | Debian 6.12 LTS 版本化内核 + initramfs + GRUB2 |
| 系统更新 | **apt**（Debian 仓库 + VirtAgentOS APT 仓库 + `unattended-upgrades`）；Web 更新页与 `virtagent-update` zip 脚本仍保留 |
| libvirt | Debian `libvirtd`，仅保留 unix socket；通过 `/etc/libvirt/libvirtd.conf` 关闭 TLS/TCP 监听；`qemu.conf` 中使用 root 运行 QEMU 以便 tap helper 配置网桥 |
| AppArmor | 通过 `/etc/apparmor.d/local/...` 放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper |
| 网络 | systemd-networkd + resolved；`virtagentd` 仍创建 `va-br0` 管理桥 |
| ISO | `mmdebstrap` + `live-boot` squashfs + isolinux/GRUB2 EFI FAT + xorriso + `debian/patch-gpt-esp.py` GPT ESP 修正 |

## 5. 使用 apt 进行更新

镜像内已配置：

```text
# /etc/apt/sources.list
deb http://mirrors.aliyun.com/debian trixie main contrib non-free-firmware
deb http://mirrors.aliyun.com/debian trixie-updates main contrib non-free-firmware
deb http://mirrors.aliyun.com/debian-security trixie-security main contrib non-free-firmware

# /etc/apt/sources.list.d/virtagentos.list
deb [trusted=yes] file:/opt/virtagentos/apt ./
```

常用操作（Live 环境可直接测试；安装到持久磁盘后同样适用）：

```bash
apt-get update
apt-cache policy virtagentos
apt-get -y upgrade
apt-get -y dist-upgrade
apt-get install --reinstall -y virtagentos   # 从本地 APT 仓库重装/升级 VirtAgentOS
```

- `unattended-upgrades` 与 `apt-daily.timer`/`apt-daily-upgrade.timer` 已启用，默认自动安装 Debian 安全更新。
- 发布新的 VirtAgentOS 版本：
  1. 修改仓库根目录 `VERSION`（如 `0.2.0`）；
  2. 执行 `bash scripts/debian-build.sh --clean` 或重新构建 `.deb`/APT 仓库；
  3. 将 `artifacts/debian/apt-repo/` 发布到 HTTP/HTTPS 文件服务器；
  4. 在目标系统中把 `/etc/apt/sources.list.d/virtagentos.list` 改为该 URL（或在构建时传 `--apt-repo-url http://.../debian`），然后：
     ```bash
     apt-get update && apt-get -y upgrade
     ```
- 当前本地/示例仓库使用 `[trusted=yes]`；生产环境建议使用 `apt-ftparchive` + GPG 签名（`Release.gpg`/`InRelease`）并在客户机导入公钥。
- 原自定义 zip 更新脚本仍保留在 `/usr/libexec/virtagentos/virtagent-update`（Web“系统更新”页仍可用于 zip 源场景），但 Debian 构建默认把 `apt` 作为首选更新方式；本轮未将 Web“系统更新”页面改造成调用 apt（可后续加 `VIRTAGENT_UPDATE_MODE=apt` 适配）。

## 6. 自动化验证

```bash
# 仅构建
bash scripts/debian-build.sh --clean

# 串口验证 BIOS + UEFI 启动、Debian 13/内核 6.12、systemd 服务、health、APT 更新与重装、
# /data 文件管理 API 与磁盘管理/文件系统工具
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
# 或 make debian-test

# 自定义分区/文件系统安装并回启验证（BIOS 或 UEFI；根/数据文件系统可组合）
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
```

`scripts/debian-iso-test.py` 对 BIOS 与 UEFI/OVMF 两种模式分别验证并输出 `DEBIAN-ISO-RESULT pass=N fail=M`，日志保存到 `artifacts/verification-debian-iso.log`。

### 当前验证结果（2026-12-26）

- Debian 13.8 Trixie amd64 最小 rootfs 由 `mmdebstrap` 干净重建成功（`--clean`），内核 `6.12.117+deb13-amd64`
- 生成的 ISO / `.deb` / APT 仓库：
  - ISO：419,430,400 字节，SHA-256 `11e24b969ba2c0689fd0e43ef59cf1fdb326f9ddd07e67bcd51ca01fe33461cb`
  - `.deb`：5,282,912 字节，SHA-256 `6f0da3da57e430a9327f07d80bcfcc37e6dcf2078ab5f892f385ba6638af58f5`
- `scripts/debian-iso-test.py`：**28 / 28 通过**（BIOS 14 项 + UEFI/OVMF 14 项：登录、Debian 13、Linux 6.12 LTS、systemd 服务全 active、无 failed unit、health API ok、`dpkg` 包版本正确、`apt-get update` 成功、`apt-cache policy` 识别本地仓库、`apt-get install --reinstall virtagentos` 成功、CLI 登录与 `vm list` 正常，以及 `/data`、自定义安装器、磁盘/文件系统工具、Web 文件管理上传/下载/路径穿越防护；日志 `artifacts/verification-debian-iso.log`）
- 持久化磁盘镜像：`bash scripts/debian-build-disk.sh --size-mb 3072` 生成 `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2`（396,536,320 字节，SHA-256 `c5ee0bcbe9a6a4dbcfa44b627731702d8ab5b6faf29744a99f593013c57dbb50`）；`scripts/debian-disk-test.py` **26 / 26 通过**（日志 `artifacts/verification-debian-disk.log`）：BIOS/GRUB 与 UEFI/GRUB 均从 qcow2 启动并登录、Debian 13 + Linux 6.12 LTS、systemd 服务全 active/无 failed、health API ok、`apt-get update` + `apt-cache policy` + `apt-get install --reinstall virtagentos` 成功；UEFI 模式下写入文件并重启同一磁盘后确认标记文件、`/var/lib/apt/lists` 与 `virtagentos` 安装状态均持久保留。测试使用临时副本，发布镜像 SHA-256 在测试前后保持不变
- 自定义安装验证（`scripts/install-test.py`）：BIOS/MBR 根 ext4 + 独立 `/data` xfs + 双网卡（ens3 DHCP、ens4 静态 10.20.30.40/24 网关/DNS）安装并回启 **21/21 通过**（日志 `artifacts/verification-install-debian-bios.log`）；UEFI/GPT 64M ESP + btrfs 根 + 独立 vfat `/data` 安装并回启 **15/15 通过**（日志 `artifacts/verification-install-debian-uefi.log`）。验证内容含独立分区挂载、UUID fstab、hostname、`/data` 可写、health API、systemd-networkd 每网卡配置及运行态 DHCP/静态 IP/DNS。
- 干净构建日志：`logs/debian-build.log`（`mmdebstrap`、chroot 定制、`mksquashfs`、`xorriso`、GPT ESP 修正）；磁盘构建日志：`logs/debian-build-disk.log`、`logs/debian-disk-grub.log`
- 当前仓库仅保留 Debian 构建代码、脚本与对应产物。
