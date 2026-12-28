# VirtAgentOS Debian 13.8 (Trixie) 独立构建

> VirtAgentOS 当前以 Debian 13.8 (Trixie) 作为唯一系统构建：构建代码位于 `debian/` 与 `scripts/debian-*.sh`，系统更新优先使用 **apt**。

## 1. 产物与定位

| 产物 | 路径 |
|---|---|
| 标准版 Debian Live hybrid ISO（BIOS + UEFI，无 WiFi） | `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` |
| WiFi 版 Debian Live hybrid ISO（BIOS + UEFI，独立发布） | `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso` |
| 标准版持久化 Debian 磁盘镜像（qcow2，BIOS + UEFI） | `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` |
| WiFi 版持久化 Debian 磁盘镜像（qcow2，BIOS + UEFI） | `artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2` |
| VirtAgentOS Debian 包（两版各自独立目录） | `artifacts/debian/virtagentos_0.1.0_amd64.deb`、`artifacts/debian-wifi/virtagentos_0.1.0_amd64.deb` |
| APT 仓库元数据（两版各自独立目录） | `artifacts/debian/apt-repo/`、`artifacts/debian-wifi/apt-repo/` |
| 校验文件与构建清单（两版各自独立目录） | 各目录下 `*.iso.sha256`、`*.qcow2.sha256`、`release-manifest.txt`、`disk-manifest.txt` |

- 基础系统：**Debian 13 (Trixie) amd64 最小化系统**（`mmdebstrap --variant=minbase` + 显式软件包列表）
- 内核：**Linux 6.12 LTS**（Debian `linux-image-amd64`，当前构建为 `6.12.117+deb13-amd64`）
- init：**systemd**
- 启动：**BIOS/isolinux + UEFI/GRUB2 2.12** 双引导；El Torito BIOS/UEFI + isohybrid MBR + GPT EFI System Partition（`C12A7328-F81F-11D2-BA4B-00A0C93EC93B`）
- 系统更新：**apt**（`trixie` / `trixie-updates` / `trixie-security` + 本地/远程 VirtAgentOS APT 仓库），并启用 `unattended-upgrades` 周期任务
- 默认账号：Live 环境串口/控制台 `root / virtagent`（Live ISO 的 tty1 自动进入安装向导，安装时输入并二次确认新 root 密码；非交互安装未指定 `--root-password/--root-password-file` 时保留镜像默认 `virtagent`）；Web/API `admin / virtagent123`
- 工作方式：Live 系统使用 Debian `live-boot`（squashfs + tmpfs overlay，启动后可按需 `apt update/upgrade`、创建/运行虚拟机；Live 运行期间的改动默认不持久化）
- 受管文件目录：`/data`（Debian `postinst` 与 rootfs 定制创建；Web 文件管理唯一可访问根目录，也可存放供创建 VM 首次启动的 ISO 镜像；AppArmor libvirt 本地规则放行 `/data/**` 读取）
- 网络管理（两版均包含）：标准版与 WiFi 版均集成 `network-manager` 软件包（`NetworkManager` 守护进程、`nmcli`、`nmtui`）。systemd-networkd 服务/套接字/wait-online 已禁用并屏蔽，保留 `systemd-resolved` 提供 DNS，NetworkManager 配置 `dns=systemd-resolved`；Live ISO 由 NetworkManager 自动为有线网卡获取 DHCP；安装器为目标系统写入每网卡 `/etc/NetworkManager/system-connections/10-<网卡>.nmconnection`（DHCP 或静态 IP/网关/DNS，主网卡 route-metric 100、其余 200），并记录 `/etc/virtagentos/primary-nic`；WiFi 版中 NetworkManager 通过 `wpa_supplicant` 后端管理无线网络
- 无线网络驱动/固件（**仅 WiFi 版**，与标准版独立发布）：WiFi 版通过 `debian/packages-wifi.txt` 集成 Debian 13 `non-free-firmware` 主流 WiFi 固件包 `firmware-iwlwifi`（Intel）、`firmware-atheros`（Qualcomm Atheros）、`firmware-realtek`（Realtek）、`firmware-brcm80211`（Broadcom/Cypress）、`firmware-mediatek`（MediaTek/Ralink）、`firmware-misc-nonfree`、`firmware-libertas`（Marvell）、`firmware-ti-connectivity`、`firmware-zd1211`、`atmel-firmware`；配套 `wireless-regdb`、`wpasupplicant`（`wpa_supplicant`/`wpa_cli`）、`iw`、`rfkill`。内核 6.12 LTS 已内置 `iwlwifi`/`ath9k`/`ath10k`/`ath11k`/`ath12k`/`rtw88`/`rtw89`/`mt76`/`brcmfmac` 等无线模块；WiFi 版的 Live ISO、安装后系统与 qcow2 包含这些固件/工具，可用 `nmcli` 或 `iw dev`、`rfkill list`、`wpa_supplicant`/`wpa_cli` 配置无线网络。标准版不安装这些 WiFi 固件包与工具（仍保留 NetworkManager/nmcli），保持原系统结构
- Web 文件管理：`/api/v1/files` 列表响应附带当前目录所在文件系统的 `diskUsage`（总/已用/可用字节与使用率百分比），新增 `GET /api/v1/files/usage?path=`；文件管理页展示当前目录磁盘空间进度条、百分比与已用/总计/可用详情，使用率 ≥80% 变黄、≥95% 变红；路径校验与文件管理一致（拒绝绝对路径/`..`/符号链接/越界）。
- PCIe 设备直通：后端 `PCIService` 从 `/sys/bus/pci/devices` 扫描 PCI/PCIe 设备（过滤 PCI 桥，读取 class/vendor/device/driver/IOMMU group/boot_vga），`GET /api/v1/pci` 与 `virtagent pci list` 展示 GPU、网卡、NVMe/SSD 等设备及 IOMMU/VFIO 状态；创建 VM 接口/CLI/Web 表单支持 `pciDevices` 多选绑定，校验地址格式/设备存在/重复/跨 VM 占用冲突，写入 libvirt `<hostdev mode='subsystem' type='pci' managed='yes'>`；VM 详情展示直通地址。宿主机需开启 IOMMU（VT-d/AMD-Vi）与 VFIO 才能实际启动直通设备。
- 安全裁剪：`debian/install-in-rootfs.sh` 删除 `/usr/share/{doc,man,info,lintian,bash-completion,locale}`、`/usr/bin/qemu-system-i386`、`/usr/bin/qemu-system-x86_64-microvm`、非 x86 QEMU 固件（skiboot/OpenBIOS/slof/u-boot/hppa/palcode/s390/dtbs 等）、`/usr/lib/udev/hwdb.d` 源文件与 `/usr/lib/grub/x86_64-efi/monolithic`；同时写入 `/etc/dpkg/dpkg.cfg.d/99-virtagentos-trim` 的 `path-exclude` 规则，使未来 apt/dpkg 安装/升级不会恢复这些非运行时文件。保留 `hwdb.bin`、x86 QEMU 固件/option ROM、GRUB 模块、`/opt/virtagentos/apt` 本地仓库、WiFi 版固件与所有运行时依赖，避免影响 apt 更新。标准版 ISO 约 **351 MiB**（rootfs 解压 621 MiB，qcow2 约 318 MiB）；独立 WiFi 版 ISO 约 **506 MiB**（rootfs 约 943 MiB，qcow2 约 477 MiB）；两版均通过 `apt-get update`、`apt-get install --reinstall virtagentos`、持久磁盘重启与 BIOS/UEFI 安装验证
- ISO 安装：`/usr/sbin/virtagent-install`（来自 `scripts/virtagent-install`，包含在 `.deb` 中）提供面向用户的**全英文**引导式人工安装流程：Live ISO 启动后 tty1 自动运行安装向导（`ConditionKernelCommandLine=boot=live` 的 `virtagent-install-tty1.service`，串口 ttyS0 保持 getty 登录；安装后的系统 `getty@tty1` 正常登录）。向导界面、提示、错误信息与 `--help` 均为英文；支持选择目标磁盘、自动分区或手动分区（可直接调用 `parted/fdisk/gdisk/sfdisk` 管理磁盘并选择已有分区）、自定义根/数据分区大小与文件系统（根 ext4/xfs/btrfs；数据 ext4/xfs/btrfs/vfat）、可选 swap、选择主网卡并逐网卡配置 DHCP/静态 IPv4/CIDR/网关/DNS、完成网卡配置后执行 `ping github.com` 连通性检查（ping 通后可选从 GitHub/GitLab/Gitee/Codeberg 用户名或自定义 URL 查询 root SSH 公钥，校验去重后写入目标系统 `/root/.ssh/authorized_keys`）、隐藏输入并二次确认 root 密码、摘要确认（`Type yes to continue`）后安装，安装完成后**默认自动重启**进入已安装系统（`--no-reboot` 可关闭自动重启）；同时保留非交互参数（`--yes`、`--root-password`/`--root-password-file`、`--primary-nic`、`--net`、`--ssh-key-source`、`--no-reboot`、`--existing-root/--existing-data/--existing-efi/--existing-swap` 等）。ISO 额外内置 `parted`、`gdisk/sgdisk`、`fdisk`、`xfsprogs`、`btrfs-progs`、`dosfstools`、`wipefs`、`iputils-ping` 等磁盘管理/文件系统/网络工具，安装后使用 GRUB BIOS/UEFI 与 UUID fstab 启动并挂载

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
# 标准版（无 WiFi）：输出到 artifacts/debian/
bash scripts/debian-build.sh --clean
# 独立 WiFi 版：输出到 artifacts/debian-wifi/
bash scripts/debian-build.sh --wifi --clean
# 或
make debian-iso          # 标准版
make debian-wifi-iso     # WiFi 版
```

脚本步骤（`scripts/debian-build.sh`）：

1. 构建静态 Go 二进制：`virtagentd`、`virtagent`、`virtagent-fetch`；
2. 生成 Debian 包 `virtagentos_<VERSION>_amd64.deb`（含 systemd unit、配置、更新脚本、AppArmor 本地规则、安装后配置脚本），标准版输出到 `artifacts/debian/`，WiFi 版输出到 `artifacts/debian-wifi/`；
3. 生成独立 APT 仓库目录 `artifacts/debian/apt-repo/` 或 `artifacts/debian-wifi/apt-repo/`（`dpkg-scanpackages` + `apt-ftparchive`）；
4. 使用 `mmdebstrap` 从 Debian 13 Trixie 仓库构建最小 rootfs（标准版软件包清单见 `debian/packages.txt`，包含 `network-manager`；WiFi 版额外合并 `debian/packages-wifi.txt` 中的 `firmware-iwlwifi/firmware-atheros/firmware-realtek/firmware-brcm80211/firmware-mediatek/firmware-misc-nonfree/firmware-libertas/firmware-ti-connectivity/firmware-zd1211/atmel-firmware` 与 `wireless-regdb/wpasupplicant/iw/rfkill`）；
5. 在 chroot 中安装 VirtAgentOS `.deb`（含 `/usr/bin/virtagentd`、`/usr/bin/virtagent`、`/usr/sbin/virtagent-install`、更新脚本与配置）并完成配置（systemd 服务、libvirt/qemu、AppArmor 放行 `/var/lib/virtagentos/**` 与 `/data/**`、NetworkManager 启用/配置与 systemd-networkd 屏蔽、resolved DNS、root 密码、串口 getty、`/data` 目录、apt 源与本地仓库、initramfs 重建），生成对应变体的 squashfs 与 hybrid ISO。

常用选项：

```bash
bash scripts/debian-build.sh --clean                 # 标准版：从头重建 rootfs（build/debian/rootfs）
bash scripts/debian-build.sh                         # 标准版：复用 build/debian/rootfs（快速迭代）
bash scripts/debian-build.sh --wifi --clean          # WiFi 版：从头重建 rootfs（build/debian-wifi/rootfs）
bash scripts/debian-build.sh --wifi                  # WiFi 版：复用 build/debian-wifi/rootfs
bash scripts/debian-build.sh --variant standard --clean
bash scripts/debian-build.sh --wifi --clean --mirror http://mirrors.tuna.tsinghua.edu.cn/debian
bash scripts/debian-build.sh --wifi --clean --apt-repo-url http://192.168.1.10/virtagentos/debian
```

> `--apt-repo-url` 会写入镜像内 `/etc/apt/sources.list.d/virtagentos.list`，从 HTTP/HTTPS APT 仓库升级 VirtAgentOS；默认使用镜像内本地仓库 `file:/opt/virtagentos/apt`（离线可用）。
> 标准版构建目录 `build/debian/`、产物目录 `artifacts/debian/`；WiFi 版构建目录 `build/debian-wifi/`、产物目录 `artifacts/debian-wifi/`；两版互不覆盖。日志在 `logs/debian-*.log`。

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
- **Live ISO 安装向导**：tty1 自动启动 `virtagent-install` 引导式安装向导（`virtagent-install-tty1.service`）；串口 ttyS0 仍可使用 `root / virtagent` 登录（自动化验证与手工排查），安装后的持久系统则恢复 tty1 普通 getty 登录
- Web 控制台：`http://<IP>:8080`，默认管理员 `admin / virtagent123`
- systemd 服务：`virtagentd.service`、`libvirtd.service`、`ssh.service`、`NetworkManager.service`、`systemd-resolved.service`（systemd-networkd 已禁用/屏蔽）
- 验证命令：
  ```bash
  uname -r                         # 6.12.x+deb13-amd64
  test -d /sys/firmware/efi && echo UEFI_OK || echo BIOS_MODE
  systemctl is-active virtagentd libvirtd ssh NetworkManager systemd-resolved
  nmcli device status
  curl -s http://127.0.0.1:8080/api/v1/health
  virtagent --server http://127.0.0.1:8080 login -u admin -p virtagent123
  virtagent --server http://127.0.0.1:8080 vm list
  ```

### 从 Debian Live ISO 引导式安装到磁盘

启动 Live ISO（BIOS 或 UEFI/OVMF）后，tty1 会自动进入 VirtAgentOS **全英文**安装向导（All prompts, errors and `--help` are English；串口 ttyS0 仍可用 `root / virtagent` 登录，登录后可随时手动运行 `virtagent-install`）：

1. 选择目标磁盘（列出所有整块磁盘）与引导模式（bios/uefi、分区表 mbr/gpt）；
2. 选择分区方式：
   - **自动分区**：设置是否创建独立 `/data` 数据分区、根分区/数据分区大小（如 `3G`、`rest`）、文件系统、可选 swap 与 UEFI ESP 大小；
   - **手动分区/复用已有分区**：进入磁盘管理菜单，直接运行 `parted`、`fdisk`、`gdisk` 或 `sfdisk` 对目标磁盘分区，然后选择根分区（以及可选的数据/EFI/swap 分区）；也可以先在 Live 环境用磁盘工具分好区再配合 `--existing-*` 非交互安装；
3. 检测全部物理以太网卡，选择**主网卡**（写入 `/etc/virtagentos/primary-nic`，默认路由 metric 100，其余网卡 metric 200），再逐网卡选择 DHCP、静态 IPv4/CIDR（可设网关和 DNS）或“不配置”；
4. 设置 root 用户密码（输入不回显，需二次确认；账号固定为 `root`）；
5. 查看安装摘要（磁盘/引导/分区/文件系统/主网卡/每网卡网络/root 密码已设置，英文界面）并输入 `yes`（提示 `Type yes to continue:`）确认；
6. 安装完成后（`Installation complete.`）**自动重启**进入已安装系统：屏幕提示 `Rebooting into the installed system in 2 seconds...` 并自动执行 `reboot`（请按提示移除 ISO/U 盘；`--no-reboot` 可关闭自动重启留在 Live 环境），重启后由目标磁盘的 GRUB 引导已安装系统。

> 分区大小输入必须带 `G`/`M` 单位（如 `4G`、`512M`）；仅输入裸数字（如 `4`）会提示 `Please include a unit (G or M)` 并重新询问，低于最小值的输入也会重新询问而不会退出安装；CLI 仍可使用 `--root-size 4G`。安装完成后访问 `http://<主机IP>:8080`，默认 Web 管理员 `admin / virtagent123`。

```bash
# 交互向导（tty1 自动启动，也可在串口/终端手动运行）
virtagent-install

# 兼容旧用法：确认 yes 后按默认单分区 ext4 安装（未指定密码时保留镜像默认 root/virtagent）
virtagent-install /dev/vda

# 非交互示例：BIOS/MBR，根 ext4 + 独立 /data xfs + 设置 root 密码
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 3G --root-fs ext4 --data-size rest --data-fs xfs \
  --root-password 'ChangeMe123'

# 从文件读取 root 密码（适合自动化；安装完成默认自动重启，--no-reboot 可关闭）
printf '%s\n' 'ChangeMe123' > /run/root-pass
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 3G --root-fs ext4 --data-size rest --data-fs xfs \
  --root-password-file /run/root-pass

# 双网卡并显式指定主网卡（ens4 静态 IP 为主网卡，ens3 DHCP 为备用）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --root-size 3G --root-fs ext4 --data-size rest --data-fs xfs \
  --primary-nic ens4 \
  --net ens3:dhcp \
  --net 'ens4:static,10.20.30.40/24,10.20.30.1,223.5.5.5;1.1.1.1' \
  --root-password 'ChangeMe123'

# UEFI/GPT + ESP，根 btrfs + 数据 vfat，可选 swap
virtagent-install --yes --disk /dev/vda --boot uefi --layout gpt \
  --root-size 3G --root-fs btrfs --data-size rest --data-fs vfat --swap-size 1G \
  --root-password 'ChangeMe123'

# 复用 parted/sfdisk/fdisk/gdisk 已分好的分区（仍会格式化所选分区）
virtagent-install --yes --disk /dev/vda --boot bios --layout mbr \
  --existing-root /dev/vda1 --existing-data /dev/vda2 --root-fs ext4 --data-fs xfs \
  --root-password 'ChangeMe123'
```

- 支持根分区 `ext4`/`xfs`/`btrfs`，数据分区 `ext4`/`xfs`/`btrfs`/`vfat`；可选 `--swap-size`、`--hostname`。`--root-password` 与 `--root-password-file` 不能同时使用，密码不能为空或包含冒号；交互模式会隐藏输入并要求二次确认，未提供密码时保留镜像默认 `root / virtagent`。
- 多网卡网络：安装向导检测物理以太网卡并**先选择主网卡**，再逐网卡询问 DHCP、静态 IPv4/CIDR（可选网关、DNS）或“不配置”；非交互模式可传 `--net eth0:dhcp --net 'eth1:static,192.168.10.50/24,192.168.10.1,223.5.5.5;1.1.1.1'`（未指定网卡默认 DHCP，`--net ethX:none` 可跳过）并用 `--primary-nic eth1` 指定主网卡。Debian 目标系统写入 NetworkManager 每网卡 `/etc/NetworkManager/system-connections/10-<网卡>.nmconnection`（DHCP `method=auto` 或静态 `address1=IP/CIDR,网关`、`dns=...`，`route-metric=100/200`），不再使用 systemd-networkd，并把主网卡名称写入 `/etc/virtagentos/primary-nic`；重启后按配置自动获取 DHCP 或应用静态 IP/网关/DNS，主网卡优先默认路由。
- 安装器复制完整 Debian rootfs（含版本化内核与 initramfs）、设置 UUID fstab、在 chroot 中设置 root 密码并安装 GRUB（BIOS `i386-pc` 或 UEFI `x86_64-efi` + `EFI/BOOT/BOOTX64.EFI`），生成的引导菜单带 `root=UUID=... rootfstype=...` 与 `initrd`。安装完成默认自动重启（`--no-reboot` 可关闭并留在 Live 环境排查）。
- 首次启动后访问 `http://<主机IP>:8080`，默认 Web 管理员 `admin / virtagent123`；tty1/串口使用安装时设置的 `root` 密码登录。

### Debian 镜像组成

| 项 | 实现 |
|---|---|
| init | systemd `virtagentd.service` + `libvirtd.service` 等 |
| 内核 | Debian 6.12 LTS 版本化内核 + initramfs + GRUB2 |
| 系统更新 | **apt**（Debian 仓库 + VirtAgentOS APT 仓库 + `unattended-upgrades`）；Web 更新页与 `virtagent-update` zip 脚本仍保留 |
| libvirt | Debian `libvirtd`，仅保留 unix socket；通过 `/etc/libvirt/libvirtd.conf` 关闭 TLS/TCP 监听；`qemu.conf` 中使用 root 运行 QEMU 以便 tap helper 配置网桥 |
| AppArmor | 通过 `/etc/apparmor.d/local/...` 放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper |
| 网络 | NetworkManager（含 nmcli/nmtui）+ resolved DNS；systemd-networkd 已禁用/屏蔽；`virtagentd` 仍创建 `va-br0` 管理桥 |
| WiFi | 主流无线固件（Intel/Qualcomm Atheros/Realtek/Broadcom/MediaTek/Marvell/TI/ZD1211/Atmel）+ 内核无线模块 + `wireless-regdb`/`wpa_supplicant`/`iw`/`rfkill` |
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
  3. 将 `artifacts/debian/apt-repo/`（标准版）或 `artifacts/debian-wifi/apt-repo/`（WiFi 版）发布到 HTTP/HTTPS 文件服务器；
  4. 在目标系统中把 `/etc/apt/sources.list.d/virtagentos.list` 改为该 URL（或在构建时传 `--apt-repo-url http://.../debian`），然后：
     ```bash
     apt-get update && apt-get -y upgrade
     ```
- 当前本地/示例仓库使用 `[trusted=yes]`；生产环境建议使用 `apt-ftparchive` + GPG 签名（`Release.gpg`/`InRelease`）并在客户机导入公钥。
- 原自定义 zip 更新脚本仍保留在 `/usr/libexec/virtagentos/virtagent-update`（Web“系统更新”页仍可用于 zip 源场景），但 Debian 构建默认把 `apt` 作为首选更新方式；本轮未将 Web“系统更新”页面改造成调用 apt（可后续加 `VIRTAGENT_UPDATE_MODE=apt` 适配）。

## 6. 自动化验证

```bash
# 仅构建（标准版 / WiFi 版）
bash scripts/debian-build.sh --clean
bash scripts/debian-build.sh --wifi --clean

# 标准版：BIOS + UEFI 启动、Debian 13/内核 6.12、systemd 服务、health、APT 更新与重装、
# tty1 安装向导、/data、磁盘/文件系统工具，并断言不包含 WiFi 固件/工具
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
# 或 make debian-test

# WiFi 版：独立 ISO，断言包含主流 WiFi 固件/模块/工具
python3 scripts/debian-iso-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso
# 或 make debian-wifi-test

# 持久化磁盘（标准版 / WiFi 版）
bash scripts/debian-build-disk.sh --size-mb 3072
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2
bash scripts/debian-build-disk.sh --wifi --size-mb 3072
python3 scripts/debian-disk-test.py --wifi --image artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.qcow2

# 自定义分区/文件系统/root 密码/主网卡/多网卡安装并回启验证（标准版）
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G

# WiFi 版安装并回启验证（加 --wifi，验证安装后系统包含 WiFi 固件/工具）
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --wifi --iso artifacts/debian-wifi/virtagentos-debian-0.1.0-amd64-wifi.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G

# 交互式安装向导端到端验证（标准版；自动分区 + 手动分区复用）
python3 scripts/install-wizard-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
python3 scripts/install-wizard-test.py --manual --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
```

`scripts/debian-iso-test.py` 对 BIOS 与 UEFI/OVMF 两种模式分别验证并输出 `DEBIAN-ISO-RESULT pass=N fail=M`；标准版日志 `artifacts/verification-debian-iso.log`，WiFi 版日志 `artifacts/verification-debian-iso-wifi.log`。磁盘测试日志 `artifacts/verification-debian-disk.log` / `verification-debian-disk-wifi.log`；安装测试日志 `verification-install-debian-{bios,uefi}.log`（标准版）与 `verification-install-debian-{bios,uefi}-wifi.log`（WiFi 版）；安装向导日志 `verification-install-debian-wizard.log`（自动分区，31 项）与 `verification-install-debian-wizard-manual.log`（手动分区复用，32 项）。

### 当前验证结果（2026-12-28）

- Debian 13.8 Trixie amd64 rootfs 使用 `mmdebstrap --clean` 分别干净构建标准版（`debian/packages.txt`，含 `network-manager`、`iputils-ping`）与 WiFi 版（额外 `debian/packages-wifi.txt`），内核 `6.12.117+deb13-amd64`；均包含全英文 tty1 安装向导、NetworkManager/nmcli/nmtui 网络管理与分区大小单位校验、网卡配置后 `ping github.com` 连通性检查与 root SSH 公钥查询（GitHub/GitLab/Gitee/Codeberg/自定义 URL，写入 `/root/.ssh/authorized_keys`），安装完成后默认自动重启
- 标准版产物（`artifacts/debian/`）：
  - ISO：368,050,176 字节（约 351 MiB），SHA-256 `7cbb998fdb2c03f69dc2b423372a0ceabbeee95158bbc7be38efe0b1fc1e695f`
  - `.deb`：5,308,904 字节，SHA-256 `4c9082324aafcc65a9595fe1c415b19d940ff2f2a5e91bbb45f0c7b91710ef52`
  - qcow2：332,935,168 字节（约 318 MiB），SHA-256 `4aec5d2a495803db7ec274422076a35500e7adaf465f56feb2fc50de3d3817dd`
- WiFi 版产物（`artifacts/debian-wifi/`）：
  - ISO：530,579,456 字节（约 506 MiB），SHA-256 `99d733670b3644a6d82c27cae8486697a742ebe782916e2486e2d8fa41e15655`
  - `.deb`：5,308,904 字节，SHA-256 `c30674fd6b915c7de501fb75c7a1ca966edb94c0d0edf1e864f741d86b4f42df`
  - qcow2：500,507,136 字节（约 477 MiB），SHA-256 `60f0be487b64e0a154633aada228a19c89629c926cc1feefefde100bb15f6202`
- `scripts/debian-iso-test.py`：标准版 **32 / 32 通过**（BIOS 16 + UEFI 16，含 NetworkManager/nmcli 服务与工具断言、不含 WiFi 固件/工具断言，日志 `artifacts/verification-debian-iso.log`）；WiFi 版 **32 / 32 通过**（BIOS 16 + UEFI 16，含 WiFi 固件/模块/工具存在断言，日志 `artifacts/verification-debian-iso-wifi.log`）
- 持久化磁盘验证（`scripts/debian-disk-test.py`）：标准版 **28 / 28 通过**（`artifacts/verification-debian-disk.log`），WiFi 版 **28 / 28 通过**（`artifacts/verification-debian-disk-wifi.log`）；均验证 BIOS/UEFI 启动、NetworkManager 服务 active、apt 更新/重装、UEFI 重启持久化，以及对应变体的 NetworkManager/nmcli 与 WiFi 缺失/就绪断言
- 非交互自定义安装验证（`scripts/install-test.py`）：标准版 BIOS **28 / 28**、UEFI **20 / 20**（`verification-install-debian-bios.log`、`verification-install-debian-uefi.log`）；WiFi 版 BIOS **28 / 28**、UEFI **20 / 20**（`verification-install-debian-bios-wifi.log`、`verification-install-debian-uefi-wifi.log`）；验证独立分区、UUID fstab、hostname、root 密码、非交互 `--ssh-key-source` 公钥拉取并持久化到 `/root/.ssh/authorized_keys`（0700/0600）、NetworkManager 每网卡 keyfile 与 route-metric、主网卡/路由优先级、双网卡 DHCP/静态 IP/DNS，以及对应变体的 WiFi 缺失/就绪断言
- 交互式安装向导验证（`scripts/install-wizard-test.py`）：标准版自动分区 **31 / 31**（包含根分区尺寸输入 `4` 被拒绝并提示带单位后重新输入 `3G` 的校验、网卡配置后 `ping github.com` 成功触发公钥查询、从本地 fixture URL 拉取公钥并过滤非法行写入 `/root/.ssh/authorized_keys`、安装完成后自动重启检测）、手动分区复用 **32 / 32**；安装后系统验证 NetworkManager 服务 active 与 `.nmconnection` 配置持久化、authorized_keys 权限与内容
- 后端/Web 新功能验证：Go 单元测试与 `go vet` 通过（PCI 地址解析、PCI 设备扫描与校验、libvirt hostdev XML、目录磁盘空间）；端到端 API/CLI **263 / 263**（含 `/files` `diskUsage`、`/files/usage`、`/pci`、拒绝非法 PCI 地址）；Web 无头浏览器 **54 / 54**（含创建表单 PCIe 直通选择器、文件管理页磁盘空间进度条/百分比/详情）
- 构建日志：`logs/debian-build.log`（标准版）、`logs/debian-build-wifi.log`（WiFi 版）、`logs/debian-build-disk.log`、`logs/debian-build-disk-wifi.log` 等；安装向导交互日志：`logs/install-wizard-live.log`、`logs/install-wizard-installed.log`、`logs/install-wizard-manual-live.log`、`logs/install-wizard-manual-installed.log`
- 当前仓库仅保留 Debian 构建代码、脚本与对应产物。
