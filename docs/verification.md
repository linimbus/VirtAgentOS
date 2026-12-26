# 验证记录（Debian 13.8 系统）

## 1. 验证环境

| 项 | 值 |
|---|---|
| 日期 | 2026-12-26 |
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

结果：**257 / 257 通过**（完整日志：`artifacts/verification-e2e.log`）。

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
| Web 文件管理（30 项） | 未认证 `/files` 401；根目录 `/data`；路径穿越 `../etc/passwd`、`%2Fetc%2Fpasswd`、`/etc/passwd`、`a/../../etc/passwd` 全部 400；嵌套 mkdir、上传、列表、下载、重命名；符号链接目录/文件下载与覆盖 403 且 `/data` 外文件未变；覆盖普通文件成功；删除根 400；递归删除目录成功；上传 `.iso` 后 `/isos` 列表、`vm create --iso` 元数据与 cdrom-first XML、首次启动后自动切换 disk-first、运行中 eject-iso 成功、非 `/data` ISO 被拒绝 | PASS |
| 网络 | 列出 `va-br0`、创建/删除 `va-br1`；VM 运行时 tap 自动绑定网桥 | PASS |
| 任务/事件/审计/健康 | `/tasks`、`/events`、`/audit`、`/health` 返回预期内容 | PASS |
| 错误处理 | 缺失 VM 错误、非法 VM 名称拒绝 | PASS |

## 3. Web 控制台验证（`scripts/web-ui-smoke.mjs`，Windows Edge Headless + CDP）

结果：**52 / 52 通过**（页面截图：`artifacts/web-ui-vm-detail.png`、`artifacts/web-ui-vnc.png`、`artifacts/web-ui-vnc-share.png`、`artifacts/web-ui-update.png`、`artifacts/web-ui-system.png`；完整日志：`artifacts/verification-web.log`；在线更新 UI 验证使用 `scripts/update-fixture-server.py` 提供测试更新源；Windows Edge 通过 `VIRTAGENT_WEB=http://<WSL-IP>:8080` 访问 WSL 开发服务，避免与宿主机 8080 Hyper-V/portproxy 冲突）。

| 验证内容 | 结果 |
|---|---|
| 登录页渲染、登录成功跳转 `#/vms`、虚拟机列表页渲染 | PASS |
| 创建表单包含“首次启动 ISO 镜像”选择器（列出 `/data` 下 `.iso`）；通过 Web 表单创建 VM 并跳转详情页 | PASS |
| 启动后状态更新为运行中；“刷新截图”自动加载 PNG 预览（`naturalWidth > 0`） | PASS |
| 打开 VNC 模态框；RFB 3.8 握手、FramebufferUpdate、canvas 非全黑像素；CDP 发送鼠标/键盘事件后代理统计增长且会话保持；关闭模态框释放会话；无未捕获 JS 异常 | PASS |
| “VNC 开放链接”卡片默认关闭、预填下一个可用端口、表单输入经过 3 秒自动刷新不被覆盖；通过 UI 启用密码 + TLS 后显示“监听中”、`vnc://` 地址与 `SHA256:` 指纹；外部端口返回原生 `RFB 003.008` 横幅；密码不回显；强制停止后显示“虚拟机未运行”；删除 VM 后返回列表 | PASS |
| 镜像管理页渲染；文件管理页渲染上传/新建目录控件与列表，通过 UI 新建目录并显示、清理成功；网络页显示 `va-br0`；任务中心列出 `vm.create`；系统状态页显示 libvirt 健康 | PASS |
| 系统更新页渲染版本信息、更新源表单与版本列表；非法源地址报错；保存测试源后列出 0.3.0/0.2.0/0.1.0；UI 升级到 0.2.0 显示成功+重启提示；本地备份回退到 0.1.0；冲突 0.3.0 失败自动回滚并显示错误；更新历史列出 apply/rollback/failed；无未捕获 JS 异常 | PASS |

## 4. Debian 13.8 (Trixie) ISO、持久磁盘与安装验证

构建产物：

| 产物 | 大小 | SHA-256 |
|---|---|---|
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.iso` | 419,430,400 字节 | `11e24b969ba2c0689fd0e43ef59cf1fdb326f9ddd07e67bcd51ca01fe33461cb` |
| `artifacts/debian/virtagentos_0.1.0_amd64.deb` | 5,282,912 字节 | `6f0da3da57e430a9327f07d80bcfcc37e6dcf2078ab5f892f385ba6638af58f5` |
| `artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2` | 396,536,320 字节 | `c5ee0bcbe9a6a4dbcfa44b627731702d8ab5b6faf29744a99f593013c57dbb50` |

- 基础系统：Debian 13.8 Trixie amd64 最小 rootfs（`mmdebstrap --variant=minbase`，内核 `6.12.117+deb13-amd64`，systemd，libvirt 11.3.0 + QEMU 10.x）
- 引导：BIOS/isolinux + UEFI/GRUB2 2.12（El Torito BIOS/UEFI + isohybrid MBR + GPT EFI System Partition，`debian/patch-gpt-esp.py` 修正）
- 更新：`/etc/apt/sources.list` 配置 `trixie` / `trixie-updates` / `trixie-security`；`/etc/apt/sources.list.d/virtagentos.list` 指向本地 `file:/opt/virtagentos/apt` 仓库，`unattended-upgrades`/apt-daily 定时器已启用
- 文件目录：`/data` 在 rootfs 中创建；Web 文件管理仅允许访问 `/data`；AppArmor libvirt 本地规则放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper

### 4.1 Live ISO 验证（`scripts/debian-iso-test.py`）

结果：**28 / 28 通过**（BIOS 14 项 + UEFI/OVMF 14 项；日志 `artifacts/verification-debian-iso.log`）。

- 两种模式均验证：登录、Debian 13 用户态、Linux 6.12 LTS、systemd 服务（`virtagentd`/`libvirtd`/`ssh`/`systemd-networkd`/`systemd-resolved`）全部 active、无 failed unit、health API ok、`.deb` 已安装、`apt-get update` 成功、`apt-cache policy` 识别 VirtAgentOS 本地仓库、`apt-get install --reinstall virtagentos` 成功、CLI 登录与 `vm list` 正常
- `/data`、自定义分区安装器 `/usr/sbin/virtagent-install`、磁盘/文件系统工具（`sfdisk`、`parted`、`sgdisk`、`gdisk`、`fdisk`、`mkfs.ext4`、`mkfs.xfs`、`mkfs.btrfs`、`mkfs.vfat`、`lsblk`、`blkid`、`wipefs`、`grub-install`）均就绪
- Live 系统内 Web 文件管理 API：上传、下载内容、路径穿越 `..%2Fetc` 返回 400、删除清理均正常

### 4.2 持久化磁盘验证（`scripts/debian-disk-test.py`）

结果：**26 / 26 通过**（日志 `artifacts/verification-debian-disk.log`）。BIOS 与 UEFI 均从 qcow2 启动并登录；Debian 13 + Linux 6.12 LTS；systemd 服务全 active/无 failed；health API ok；`apt-get update`、`apt-cache policy`、`apt-get install --reinstall virtagentos` 成功；UEFI 写入标记文件并重启同一磁盘后标记文件、`/var/lib/apt/lists` 与 `virtagentos` 安装状态均持久保留；测试使用临时副本，发布 qcow2 哈希前后一致。

### 4.3 自定义分区/文件系统与多网卡安装验证（`scripts/install-test.py`）

- **BIOS/MBR**：根分区 ext4 3 GiB + 独立 `/data` xfs，双网卡 `ens3` DHCP + `ens4` 静态 `10.20.30.40/24`（网关 `10.20.30.1`、DNS `223.5.5.5;1.1.1.1`）；安装后从磁盘经 GRUB BIOS 启动，验证 `/` ext4、`/data` xfs、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID` 引导参数、`virtagentd` health API、`/data` 文件管理配置、systemd-networkd 每网卡 `10-<网卡>.network` 持久化与运行态双网卡 DHCP/静态 IP/DNS 全部生效：**21 / 21 PASS**（日志 `artifacts/verification-install-debian-bios.log`）。
- **UEFI/GPT**：64 MiB ESP + 根分区 btrfs 3 GiB + 独立 `/data` vfat；安装后经 UEFI/OVMF + GRUB 启动，验证 ESP 引导、btrfs/vfat 挂载、独立分区、UUID fstab、hostname、`/data` 可写、内核 `root=UUID`、health API 与文件管理配置：**15 / 15 PASS**（日志 `artifacts/verification-install-debian-uefi.log`）。

## 5. Go 单元测试与静态检查

```bash
cd backend
GOPROXY=off go test -mod=vendor ./...
GOPROXY=off go vet -mod=vendor ./...
```

`internal/service`（文件管理路径校验/符号链接防护/CRUD/ISO 校验）与 `internal/vmhost`（ISO cdrom-first XML 构建）测试通过。

## 6. 持续验证命令

```bash
# 重建 Go 二进制 + 部署到 WSL
make build-go
bash scripts/dev-deploy.sh

# API/CLI 端到端验证（257 项）
bash scripts/verify-e2e.sh | tee artifacts/verification-e2e.log

# Web 控制台验证（Windows 侧 Node + Edge；需更新测试源与 WSL 地址）
python3 scripts/update-fixture-server.py --dir /tmp/virtagent-update-fixture --port 19090 \
  --prepare-root /var/lib/virtagentos/update-root --data-dir /var/lib/virtagentos
# 设置 VIRTAGENT_WEB=http://<WSL-IP>:8080 与 VIRTAGENT_UPDATE_SOURCE=http://127.0.0.1:19090/
node scripts/web-ui-smoke.mjs | tee artifacts/verification-web.log

# Debian 构建与验证
bash scripts/debian-build.sh --clean
python3 scripts/debian-iso-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso
bash scripts/debian-build-disk.sh --size-mb 3072
python3 scripts/debian-disk-test.py --image artifacts/debian/virtagentos-debian-0.1.0-amd64.qcow2
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot bios --root-fs ext4 --data-fs xfs --disk-size 6G --root-size 3G --multi-nic
python3 scripts/install-test.py --iso artifacts/debian/virtagentos-debian-0.1.0-amd64.iso \
  --boot uefi --root-fs btrfs --data-fs vfat --disk-size 6G --root-size 3G
```
