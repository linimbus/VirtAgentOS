# VirtAgentOS 架构设计（P0 实现，面向 P1–P3 扩展）

## 1. 总体架构

```
┌──────────────────────────────────────────────────────────────────────────┐
│                         用户与外部系统                                    │
│   virtagent CLI       Web 控制台 (内嵌 SPA)        REST API / 后续 AI 工具 │
└───────────────┬──────────────────┬──────────────────────────┬────────────┘
                │  HTTP/JSON       │  Cookie / Token          │
┌───────────────▼──────────────────▼──────────────────────────▼────────────┐
│                        virtagentd (Go 单一静态二进制)                      │
│  ┌─────────────┐ ┌──────────────┐ ┌───────────────┐ ┌──────────────────┐ │
│  │ Auth (HMAC  │ │ API / Router │ │ TaskManager   │ │ EventLog /       │ │
│  │ + bcrypt)   │ │ /api/v1/*    │ │ (异步任务)     │ │ AuditLog (JSONL) │ │
│  └─────────────┘ └──────┬───────┘ └───────────────┘ └──────────────────┘ │
│                         │ 服务层                                        │
│  ┌──────────────┐ ┌─────▼────────┐ ┌──────────────┐ ┌─────────────────┐ │
│  │ VMService    │ │ ImageService │ │ NetworkSvc   │ │ Health/Storage  │ │
│  │ 生命周期/同步 │ │ qcow2/校验   │ │ 网桥/统计     │ │ UpdateService   │ │
│  └──────┬───────┘ └─────┬────────┘ └──────┬───────┘ └────────┬────────┘ │
└─────────┼───────────────┼─────────────────┼──────────────────┼──────────┘
          │               │                 │                  │ exec virtagent-update
          │               │                 │                  │ + virtagent-fetch (HTTP/HTTPS)
          │ libvirt RPC   │ qemu-img        │ iproute2 (ip -j)
┌─────────▼───────────────▼─────────────────▼─────────────────────────────┐
│   libvirtd (QEMU/KVM driver)          Linux 桥接网络 va-br0              │
│   └─ qemu-system-x86_64 (KVM 或 TCG)  └─ tap 设备 (qemu-ifup/down)        │
│       ├─ virtio-blk 磁盘 qcow2                                           │
│       ├─ virtio-net 网卡                                                  │
│       ├─ VNC 后端 (127.0.0.1 自动端口) ←─ WebSocket RFB 代理 (virtagentd 认证)
│       │                                  └─ 原生 VNC 开放链接代理 (每 VM 独立端口, 可选 VNC 密码/VeNCrypt TLS, 默认关闭)
│       └─ virtio-serial/串口日志                                           │
└─────────────────────────────────────────────────────────────────────────┘
持久化：/var/lib/virtagentos/{vms,disks,images,tasks,serial,tap-bridge,secrets,vnc-tls,updates}/ + JSON 元数据
受管文件根目录：/data（Web 文件管理唯一可访问目录，也可存放 ISO 镜像；与系统/运行时数据目录分离）
```

## 2. 技术选型与理由

| 层 | 选型 | 说明 |
|---|---|---|
| 系统构建 | **Debian 13.8 (Trixie) amd64** | `debian/` + `scripts/debian-build.sh`：`mmdebstrap --variant=minbase` 构建最小 rootfs，打包 `.deb`/APT 仓库，生成 BIOS+UEFI hybrid ISO 与持久化 qcow2。 |
| 内核 | Debian `linux-image-amd64` 6.12 LTS | 版本化内核 + initramfs + GRUB2；支持 ext4/xfs/btrfs/vfat 根/数据分区与 KVM/virtio 等虚拟化宿主机能力。 |
| 用户态 | glibc + systemd + AppArmor | systemd 管理 `virtagentd.service`、`libvirtd.service`、`NetworkManager`、`resolved` 等；NetworkManager（含 nmcli/nmtui）管理网络，systemd-networkd 已屏蔽；AppArmor 本地规则放行 `/var/lib/virtagentos/**`、`/data/**` 与 tap helper。 |
| 虚拟化 | **libvirt** + QEMU/KVM | Debian 提供 libvirtd/virsh/virtlogd；Go 通过纯 Go libvirt RPC 客户端 `github.com/digitalocean/go-libvirt` 直接与 libvirtd Unix socket 通信，无需 cgo，可静态编译后打入 rootfs。 |
| 管理面 | **Go 1.27**（静态二进制） | 单二进制 `virtagentd` 同时提供 REST API 与内嵌 Web 静态资源；`virtagent` 为统一 CLI。 |
| 前端 | 原生 HTML/CSS/JS 单页应用（go:embed） | 无 Node 构建链、无外部 CDN，离线可用。 |
| 网络工具 | iproute2、bridge-utils、iptables/nftables、dnsmasq（libvirt 依赖） | 保留 `ip`、`brctl`、`qemu-img`、`qemu-system-x86_64`、`virsh`、`qemu` 完整基础工具链。 |
| 存储 | qcow2 + 本地目录 | 镜像目录只读作为 backing file；虚拟机磁盘为带 backing file 的 qcow2 增量盘。 |

## 3. 数据模型与持久化

- 运行时数据根目录：`/var/lib/virtagentos`（环境变量 `VIRTAGENT_DATA_DIR` 可改）
  - `vms/<uuid>.json`：虚拟机配置（名称、vCPU、内存、磁盘、网络、MAC、VNC 监听、`vncShare` 开放链接配置等；不保存 VNC 密码）
  - `secrets/vnc-<uuid>`：每台虚拟机的 VNC 密码（权限 `0600` 的受限密钥文件；API 不返回，删除 VM 时清理）
  - `vnc-tls/server.crt`、`vnc-tls/server.key`：未通过环境变量提供证书时自动生成并复用的自签 TLS 证书/私钥（私钥 `0600`）
  - `disks/<uuid>.qcow2`：虚拟机磁盘
  - `images/<uuid>.qcow2` 与 `images/<uuid>.json`：基础镜像与元数据（大小、虚拟大小、SHA-256、校验状态）
  - `tasks/<uuid>.json`：异步任务（状态、进度、步骤、错误、结果）
  - `serial/<uuid>.log`：虚拟机串口输出
  - `tap-bridge/<tap>`：tap 设备到网桥的映射（供 qemu-ifup 使用）
  - `auth.json`：管理员 bcrypt 密码哈希 + 会话签名密钥（0600）
  - `audit.jsonl`、`events.jsonl`：追加写审计与事件日志
  - `bridges.json`：系统管理/创建过的桥接网络
  - `updates/config.json`：更新源地址与自动重启开关
  - `updates/state.json`：最近一次更新/回退操作（阶段、进度、错误、是否自动回滚、是否待重启）与最近 50 条历史
  - `updates/backups/<fromVersion>-<时间>/`：更新前增量备份（`files.tar.gz`、`existing.list`、`added.list`、`meta.json`，权限 0700）与回退前安全备份
  - `updates/update.log`：更新脚本执行日志（含各阶段进度与错误）
  - 系统版本标记：`/etc/virtagentos/version`（默认位于更新根目录之下；`VIRTAGENT_UPDATE_ROOT` 可指向沙箱验证目录）
- 虚拟机配置同时持久化到 libvirt 的持久域定义；守护进程启动时从磁盘加载元数据，并由后台 2 秒同步循环（`SyncStates`）与 libvirt 实际状态对齐。异常退出（crashed/failed）会更新状态、`lastError` 并写入 `vm.crashed` 事件与审计记录。
- 服务重启时，处于 `queued/running` 的任务被标记为失败（`任务因服务重启而中断`），已完成任务与虚拟机配置保留。

## 4. 虚拟机生命周期与 libvirt XML

- 创建：生成 UUID/MAC/tap 名称 → 按 `disks[]` 逐块 `qemu-img create -f qcow2|raw [-F qcow2 -b 镜像]` 创建磁盘 → 为 `nics[]` 写 tap 映射 → 需要时生成 cloud-init seed ISO（`genisoimage -volid CIDATA`）/UEFI NVRAM 副本 → 生成持久化域 XML → `DomainDefineXML` → 保存 JSON。任何失败按已创建文件/tap/密钥回滚清理。
- 首次从 ISO 启动：创建请求可携带 `isoPath`（仅允许 `/data` 下非符号链接的 `.iso` 普通文件，由 `FileService.ResolveISO` 校验；错误导致创建任务失败并回滚磁盘）。域 XML 附加 q35 SATA 光驱 `<disk device='cdrom'>` 与 `<readonly/>`，boot order 为 `cdrom`→`hd`，VM 元数据记录 `isoPath` 与 `isoFirstBoot:true`。首次 `start` 成功后立即以相同 VM 参数重新 `DomainDefineXML` 更新持久（inactive）定义为 `hd`→`cdrom` 并清除 `isoFirstBoot`：当前运行实例已按 CD-ROM 优先引导，安装程序重启/再次启动时则按磁盘优先引导，而 ISO 仍保持挂载供安装读取。`POST /vms/{id}/eject-iso` 对运行中的 VM 通过 `DomainUpdateDeviceFlags(live)` 弹出介质，再重定义移除光驱并清空元数据；停止状态直接重定义。显式 `bootOrder` 优先于默认 ISO/硬盘顺序。
- 域 XML 关键点：`machine='q35'`、可选 UEFI `<loader type='pflash'>` + `<nvram>`、`<memory>`（最大）/`<currentMemory>`（当前）+ `virtio` memballoon、可选 CPU 模式/型号/拓扑、多磁盘（`<driver cache/io/discard>`、目标设备 sda/sdb 保留给光驱）、多 `<interface type='ethernet'>`（每 NIC 独立 MAC/tap/model）、`<boot dev>` 顺序与 `bootmenu`、`<graphics type='vnc'>`（监听/固定端口/密码）、`<video>`（virtio/qxl/vga/cirrus/bochs/none、显存/heads）、`qemu-xhci` USB 控制器/tablet/USB hostdev、`<serial type='file'>` 串口日志、`<on_crash>destroy</on_crash>` 便于捕获异常退出。
- 离线克隆（`VMService.Clone`、`POST /vms/{id}/clone`、CLI `vm clone`、Web“克隆”按钮）：校验新名称后检查源 VM 是否运行；运行中先 `DomainShutdown` 优雅停止并等待最多 5 秒，超时则 `DomainDestroy` 强制停止，并把源 VM 标记为 stopped；随后对每块磁盘执行 `qemu-img convert -f <format> -O <format>` 生成独立副本（展开 backing 链、清除 `imageId`，保留格式/总线/cache/io/discard/readonly/容量/目标设备名），生成新 UUID、新 MAC/tap（`validateNICsForRequest`）、新串口日志，复制 UEFI NVRAM 文件与 cloud-init/VNC 密钥并重新生成 `CIDATA` seed ISO，VNC 固定端口归零、VNC 开放链接默认关闭、PCIe 直通设备不复制、快照不复制；`DomainDefineXML` + 元数据保存成功后若源 VM 原为运行状态则调用 `Start` 重启（defer 保证失败/取消时也尝试重启），克隆失败时清理全部新文件/tap/密钥/NVRAM 并保持源 VM 运行；任务类型 `vm.clone` 记录进度与审计/事件（`vm.cloned`、`vm.clone_source_stopped`/`restarted`）。
- 扩展配置（P0/P1）：`VMService.Update` 支持 `PUT/PATCH /vms/{id}` 部分更新：停止状态可修改标量/列表配置、重定义持久域 XML、新增/移除磁盘文件、`qemu-img resize` 扩容、重新生成 cloud-init seed/NVRAM/密钥；运行中仅允许描述、自动启动、在线内存 balloon（`DomainSetMemoryFlags` live）与 qcow2 磁盘在线扩容（`DomainBlockResize`），其他结构变更返回 400 并提示先关机。快照使用 `qemu-img snapshot -c/-a/-d` 对全部 qcow2 磁盘做离线内部快照，UEFI 额外备份/恢复 NVRAM 文件。`VMService.AutoStartVMs` 在服务启动时启动 `autoStart` 且处于停止状态的 VM。cloud-init 密码与后端 VNC 密码分别保存于 `secrets/cloudinit-<id>`、`secrets/vnc-qemu-<id>`（0600），不写入 VM JSON/API 响应。
- 加速模式：`VIRTAGENT_ACCEL=auto` 通过 `KVM_GET_API_VERSION` ioctl 判断 `/dev/kvm` 是否真正可用（仅 stat 设备节点不足以判断容器/WSL 场景）。无 KVM 时自动使用 QEMU TCG（`domain type='qemu'`），因此在 WSL 无嵌套虚拟化环境中也可完成功能验证；在物理机/支持嵌套虚拟化的环境中自动使用 KVM。
- 操作语义：
  - `start` 启动持久域；`stop` 发送 ACPI 优雅关机（`DomainShutdown`），状态先进入 `shutting-down`，由同步循环更新为 `stopped`；
  - `force-stop` 调用 `DomainDestroy`（对应“强制停止”）；
  - `reboot` 调用 `DomainReboot`；
  - `delete` 若运行中则先强制停止，再 `Undefine`，清理磁盘、串口日志、tap 映射和元数据。
- 截图：通过 `virsh screenshot`（走 libvirt）得到 PPM 画面，Go 内置 `image/png` 编码转换为 PNG 返回；若 virsh 不可用则回退到 libvirt RPC 流式截图。Web 详情页直接展示 PNG 预览，CLI 可保存为 `.png`。
- 控制台：VNC 后端由 libvirt 启动时自动分配端口并默认仅监听回环 `127.0.0.1`（`VIRTAGENT_VNC_LISTEN` 默认 `127.0.0.1`，抑制为通配/空值时连接地址映射到本机回环）；`virtagentd` 提供认证的 `GET /api/v1/vms/{id}/vnc` WebSocket RFB 代理（标准库手写 RFC 6455 升级，二进制帧双向转发 RFB 字节流，校验 `va_session` Cookie/令牌与同源 `Origin`，非运行虚拟机返回 `409`）。`/console` 返回 `vncUri`（`ws://<host>/api/v1/vms/<id>/vnc`）、`vncWebSocketPath`、`transport:"websocket-rfb"`、`proxy:true`、后端 `listen`/`port` 与串口日志；CLI `vm console` 输出代理地址和回环后端地址。
- VNC 开放链接（原生 VNC 客户端）：`VNCShareManager` 为每台启用该功能的 VM 在 `VIRTAGENT_VNC_SHARE_LISTEN`（默认 `0.0.0.0`）上绑定独立端口（`1024-65535`，不与 API 端口、其他 VM 配置端口或当前已监听端口冲突；默认关闭），由 `GET/PUT /api/v1/vms/{id}/vnc-share` 与 Web 详情页配置卡片管理，持久化在 VM 的 `vncShare` 字段与 `secrets/vnc-<id>` 密钥文件。代理在外部侧执行 RFB 3.8 握手：非 TLS 时提供 `None(1)` 或 `VNC Authentication(2)`（16 字节挑战 + DES，密码最多 8 字节且位反转、常量时间比较）；开启 TLS 时使用 VeNCrypt（安全类型 `19`，版本 0.2）并在客户端选择子类型（`X509None(260)`/`TLSNone(257)`/`X509Vnc(261)`/`TLSVnc(258)`）后完成 TLS 握手。认证通过后代理以 RFB 客户端身份连接 QEMU 回环后端（None 认证）并双向透明转发；虚拟机未运行时返回状态 `vm-stopped` 且新连接立即关闭、不发送 RFB 数据；端口/配置修改立即生效，绑定失败返回 `409 port_unavailable` 并回滚；守护进程启动及周期 `Reconcile` 自动恢复已启用 VM 的监听（按 `VMService.mu -> VNCShareManager.mu` 固定锁序），删除 VM 时关闭监听并清理密钥文件。TLS 证书优先用 `VIRTAGENT_VNC_TLS_CERT`/`VIRTAGENT_VNC_TLS_KEY`，否则自动生成并复用 `<dataDir>/vnc-tls/` 自签证书，API 返回 `SHA256:...` 指纹。
- 在线系统更新：`UpdateService` 管理更新源配置（`<dataDir>/updates/config.json`）、版本索引校验/缓存与运行状态，并通过任务系统异步执行外部脚本 `/usr/libexec/virtagentos/virtagent-update`（执行参数含 `--data-dir`、`--root`、`--no-reboot`），脚本输出 `[N%] 消息` 由 Go 解析为任务步骤进度。更新源为 HTTP/HTTPS 文件目录（`index.json` 列出各版本 zip 包及其 SHA-256），更新包 zip 内包含 `manifest.json`（产品/版本/关键文件校验和）与 `rootfs.tar.gz`（完整 root 文件系统，含 `boot/vmlinuz` 与 `/lib/modules`，排除运行时数据目录）；HTTPS 由静态 Go 小工具 `virtagent-fetch` 下载并校验 SHA-256（Debian 系统 CA 信任包位于 `/etc/ssl/certs/ca-certificates.crt`）。脚本解压校验后对将被覆盖的现有文件创建增量备份（`updates/backups/`），再按文件原子替换（先复制为同目录 `.virtagent-new.*` 临时文件再 `mv -f`，避免覆盖运行中二进制出现 ETXTBSY；目标冲突为目录等失败会触发回滚），更新后校验版本文件、内核与 manifest 关键文件哈希。任何应用阶段失败自动恢复备份、删除新增文件并在 `state.json` 记录 `failed + rolledBack` 与错误；成功时记录 `success + rebootRequired`，默认延迟 5 秒后台执行 `reboot`（`--no-reboot` 或测试根目录不真实重启，仅提示重启）；`virtagentd` 启动时若运行版本已等于上次成功操作目标版本则标记 `bootCompleted`。回退支持源版本包（降级/切换，`--record-action rollback`）与本地备份恢复（先对当前文件创建安全备份，失败可恢复），任务不可取消以避免中途终止脚本。开发部署把 `VIRTAGENT_UPDATE_ROOT` 指向 `<dataDir>/update-root` 沙箱以便安全验证；目标系统默认为 `/`。
- Web VNC 客户端：`webui/dist/vnc.js` 为无外部依赖的 RFB 3.8 客户端（Raw + DesktopSize 伪编码、canvas 像素渲染、键鼠 `KeyEvent`/`PointerEvent` 映射、右键/滚轮、Ctrl+Alt+Del、断线/关闭释放按键与鼠标状态）；详情页通过独立模态框承载，避免状态自动刷新破坏画面。

> 权限说明：Debian 包内 `qemu.conf` 将 `user/group` 设置为 `root`，使 tap helper 脚本具备配置网桥权限；后续可改为 `qemu` 用户 + 受控 setuid `qemu-bridge-helper` / 预创建 tap，实现最小权限。

## 5. 镜像与存储

- 导入：API 支持 `multipart/form-data` 流式上传（CLI/Web 使用）或管理员本地 `sourcePath`（复制保留源文件）。`qemu-img info --output=json` 校验必须为 qcow2；流式 SHA-256 计算；归档到 `images/<uuid>.qcow2`。
- 校验：`qemu-img check -U --output=json` + SHA-256 对比，结果写入元数据（`ok`/`failed`）。
- 引用关系：任何虚拟机通过 `imageId` 引用镜像时禁止删除，错误信息列出引用虚拟机名称。
- 基于镜像创建虚拟机：`qemu-img create -f qcow2 -F qcow2 -b <image> <disk> <size>G`，磁盘容量不得小于镜像虚拟容量。
- 存储容量：`statfs` 统计总容量/已用/可用，另统计镜像目录和磁盘目录实际占用。

## 5a. 受管文件管理（仅 `/data`）

- `FileService` 以 `VIRTAGENT_FILE_ROOT`（默认 `/data`）为硬性根目录，`CleanRelative` 拒绝绝对路径、盘符、反斜杠、NUL、任何 `..` 段与超长路径；`resolve` 对路径逐级 `Lstat` 并拒绝任何符号链接组件，同时以 `filepath.Rel` 复核解析结果位于根目录内，防止符号链接/路径穿越逃逸。目录列举也跳过/标记符号链接，下载与删除同样拒绝符号链接。
- API：`GET /files`（列出）、`POST /files/upload`（multipart 流式上传到临时文件 → `fsync` → 原子 rename，保留已存在普通文件权限；拒绝覆盖目录/符号链接）、`GET /files/download`（`ServeContent` 支持 Range，`Content-Disposition: attachment`）、`POST /files/mkdir`、`POST /files/rename`、`DELETE /files`（递归删除目录，禁止删除根）、`GET /isos`（递归发现 `/data` 下 `.iso` 供创建 VM 选择）。所有操作认证并写入审计。
- 根目录 `/data` 在 Debian `postinst`/rootfs 定制、安装器目标系统与持久磁盘中创建；AppArmor libvirt 本地规则放行 `/data/**` 以便 QEMU 读取 ISO。
- Web“文件管理”页面提供面包屑目录导航、多文件上传、新建目录、下载、重命名、删除与“创建 VM”快捷入口（ISO 文件）。

## 6. 网络

- 默认管理网桥 `va-br0`（`192.168.200.1/24`，环境变量可改），守护进程启动时确保创建，后台每 30 秒自愈检查一次。
- 通过 `ip -j` 解析链接、地址、桥成员和基础检查项；桥在管理上 UP 但无端口/无载波（operstate DOWN）时仍视为健康。
- API/CLI/Web 支持查看桥、宿主机接口、成员和连通性检查；可创建/删除额外桥（默认桥禁止删除，有成员绑定时拒绝删除）。
- 虚拟机网卡：每个 VM 创建时分配唯一 MAC 和 tap；qemu-ifup 根据映射文件将 tap 加入指定桥。删除虚拟机或关机时由 qemu-ifdown 解绑。

## 7. 认证、授权、审计（P0 基础，P1 扩展）

- 首次启动从环境变量/配置创建管理员账号（默认 `admin` / `virtagent123`，存入 `auth.json` 的 bcrypt 哈希）。
- 登录返回 HMAC-SHA256 签名令牌（24h 有效），支持 `Authorization: Bearer`（CLI/API）与 `HttpOnly` Cookie（Web）。
- 除 `/api/v1/health`、`/api/v1/auth/login` 与静态页面外，所有 API 均要求认证；WebSocket VNC 代理在建连时校验登录令牌/Cookie 与同源 `Origin`。管理服务默认显式监听 `0.0.0.0:8080`（`VIRTAGENT_LISTEN=0.0.0.0:8080`），VM VNC 后端保持回环隔离。
- 外部 VNC 开放链接默认关闭；启用后由 `virtagentd` 在独立端口提供原生 RFB 代理，可选 VNC 密码认证与 VeNCrypt TLS（自签证书指纹可通过 API/UI 核对）。非 TLS 且无认证模式仅建议在受信网络使用。
- 在线系统更新仅允许已认证管理员调用；更新源限定 `http://`/`https://`，版本号/文件名/路径与索引格式严格校验，更新包按索引 SHA-256 校验后再解压；解压拒绝绝对路径与 `..` 路径穿越。更新/回退操作写入审计与事件，脚本失败自动回滚并明确报错；Live 临时根文件系统拒绝在线更新（需安装到磁盘）；开发部署通过 `VIRTAGENT_UPDATE_ROOT` 沙箱隔离验证，目标系统默认更新 `/` 并在成功后自动重启。
- 所有变更操作写入审计记录（操作者、动作、资源、参数、结果、错误、来源地址）；关键状态变化写入事件流并在 Web“系统状态”页展示。
- P1 在此之上扩展角色（只读/普通/管理员/服务账号）、API 令牌管理、高危确认与配额。

## 8. 异步任务

- `TaskManager` 内存表 + `tasks/<uuid>.json` 持久化；每个任务包含类型、状态（queued/running/succeeded/failed/cancelled）、进度 0–100、消息、错误、步骤列表、参数、结果、操作者。
- 当前使用异步任务的操作为：虚拟机创建（`vm.create`）、镜像导入（`image.import`）。CLI 自动轮询并显示进度；Web 创建/上传表单展示进度条与步骤；任务中心展示全部任务，支持取消请求。
- 任务执行函数支持 `context.Context`，P1 将用于取消、重试和失败回滚。

## 9. REST API 与 CLI

- API 前缀 `/api/v1`，JSON 请求/响应；错误统一为 `{"error":{"code":"...","message":"..."}}`。
- CLI `virtagent` 支持全局 `--server`、`--token`、`--json`，涵盖 `login`、`vm`、`image`、`network`、`task`、`system` 子命令，便于脚本化和自动化验收。
- 详见 `docs/api.md`。

## 10. Web 控制台

- 登录页、虚拟机列表、创建/编辑表单（异步创建进度、ISO 首次启动选择器、UEFI、CPU 模式/型号/拓扑、多磁盘与总线/缓存/IO、多网卡型号/MAC、引导顺序/bootmenu、cloud-init、VNC/显卡、USB/输入、PCIe 直通选择）、详情页（高级配置/多磁盘/多网卡/运行状态/资源占用/ISO 挂载状态与弹出按钮/克隆按钮/VNC 后端与代理地址/快照创建恢复删除/截图/串口日志/VNC 开放链接配置卡片）、VNC 实时控制台模态框（canvas 画面、键鼠/滚轮/Ctrl+Alt+Del/连接与断开）、镜像管理（上传/进度/校验/引用/删除）、文件管理（仅 `/data`：面包屑、上传、新建目录、下载、重命名、删除、ISO 创建 VM 快捷入口）、网络状态（桥/接口/检查/创建/删除）、任务中心（进度/错误/取消）、资源监控（实时 CPU/主频/内存/网络/磁盘、CPU 策略设置、硬件/OS/软件与服务状态、SQLite 历史趋势图/数据库统计/配置快照、立即采样）、定时任务（自定义 Shell 脚本、每天/每周调度、创建/编辑/删除/启用/停用/立即执行/运行日志）、系统更新页（版本概览、更新源与自动重启配置、可用版本检查、按版本升级/回退、本地备份回退、失败/自动回滚错误提示与重启提示、更新历史）、系统状态（健康服务/存储/配置/事件/审计）。
- 详情页“VNC 开放链接”卡片：启用开关、端口（预填后端建议的下一个可用端口，动态避开 QEMU 回环后端已占用端口）、认证方式（无认证/VNC 密码及最多 8 字节密码）、TLS 开关与清除密码选项；展示 `host:port`、`vnc://host:port`、运行状态（已关闭/监听中/虚拟机未运行/错误）与 TLS SHA-256 指纹。详情页按区域增量刷新（保持独立 VNC 开放链接表单节点及输入内容不被 3 秒轮询覆盖，未编辑时同步更新建议端口）。
- 每 2–8 秒自动刷新；操作前确认（如删除）；错误通过 Toast 与表单内提示展示。

## 11. Debian 构建与镜像

- 构建代码：`debian/`（`packages.txt`、`install-in-rootfs.sh`、`pkg/postinst` 等、`virtagentd.service`、`virtagentos.conf`、isolinux/GRUB 配置、`patch-gpt-esp.py`）与 `scripts/debian-build.sh`/`debian-build-disk.sh`。
- 构建流程：打包 Go 二进制与 `/usr/sbin/virtagent-install` 等为 `.deb` 并生成本地 APT 仓库 → `mmdebstrap --variant=minbase` 安装 Debian 13 Trixie 及 `linux-image-amd64`、`live-boot`、`libvirt-daemon-system`、`qemu-system-x86`、`apparmor`、`unattended-upgrades`、`parted/gdisk/xfsprogs/btrfs-progs/dosfstools/fdisk`、`whiptail`（Debian 安装器风格 TUI 界面库）、GRUB 工具、`network-manager` 等；标准版使用 `debian/packages.txt`，独立 WiFi 版通过 `--wifi` 额外合并 `debian/packages-wifi.txt`（主流 WiFi 固件 `firmware-iwlwifi/firmware-atheros/firmware-realtek/firmware-brcm80211/firmware-mediatek/firmware-misc-nonfree/firmware-libertas/firmware-ti-connectivity/firmware-zd1211/atmel-firmware` 与 `wireless-regdb/wpasupplicant/iw/rfkill`）→ chroot 内安装 `.deb` 并配置 systemd/libvirt/AppArmor/NetworkManager/resolved/apt/`/data`/串口 getty/Live ISO tty1 安装向导服务（禁用并屏蔽 systemd-networkd）→ 生成各自独立目录（`artifacts/debian/` 与 `artifacts/debian-wifi/`）的 squashfs 与 hybrid ISO。
- 引导：BIOS/isolinux + UEFI/GRUB2 EFI FAT（El Torito BIOS/UEFI、isohybrid MBR + GPT ESP）；`debian/patch-gpt-esp.py` 修正 GPT ESP 类型 GUID。
- 持久磁盘：`scripts/debian-build-disk.sh` 生成 GPT（BIOS boot + ESP + ext4 root）qcow2，同时安装 BIOS GRUB i386-pc 与 UEFI GRUB x86_64-efi；apt 状态与 `/data`、`/var/lib/virtagentos` 持久化。
- 后台定时任务（`internal/service/schedules.go`）：`ScheduleService` 持久化任务定义到 `<dataDir>/schedules.json`（0600）与每任务运行日志 `<dataDir>/schedule-runs/<id>.json`（最多保留 50 条、单次合并输出最多 16 KiB），后台每 2 秒检查到期任务。支持 `daily`（每天）与 `weekly`（星期 1–7，周一=1/周日=7）的 `HH:MM` 调度，计算严格晚于当前时间的 `nextRunAt`；启用/停用/修改时重算下次执行时间，禁用清空 `nextRunAt`；服务重启时恢复任务并将过期的原地 `nextRunAt` 推进到下一个未来时间（不补跑错过周期），中断的 running 状态记为失败。脚本通过 `/bin/sh -c` 执行，支持可选绝对路径工作目录、1–3600 秒超时（默认 300）、进程组终止（cancel/timeout 杀死整个脚本进程组）及 `VIRTAGENT_SCHEDULE_ID/NAME/RUN_ID/TRIGGER` 环境变量；输出/退出码/耗时/状态/触发来源持久化。执行通过 `TaskManager` 提交 `schedule.run` 任务（任务中心可见/可取消），每任务并发保护（运行中不可重复触发或删除）；CRUD/启停/立即执行均写审计，创建/修改/启停/删除/触发/完成写事件。Web“定时任务”页（`#/schedules`）提供脚本表单、调度类型/时间/星期/超时/工作目录/启用设置、任务列表、编辑、启停、立即执行、运行日志面板与删除。
- 系统资源监控（`internal/service/monitor.go`、`monitor_db.go`）：`MonitorService` 在 `NewApp` 中初始化并随 `RunBackground` 启动后台采样（默认每 5 秒）。从 `/proc` 与 `/sys` 采集：CPU 总/分项/每核心使用率（双采样差值）、CPU 主频（`cpufreq/scaling_cur_freq`，缺失时回退 `/proc/cpuinfo` 的 `cpu MHz`）、负载/进程、内存/Swap、各网卡累计字节/包/错误/丢包与实时速率（`/proc/net/dev` 差值，结合 `/sys/class/net` 状态/MAC/速率与地址）、文件系统占用率（`/proc/mounts` + `statfs`，跳过只读辅助系统挂载）、温度（thermal_zone/hwmon）、OS/内核/架构/运行时长、CPU 厂商/型号/物理与逻辑核心/缓存、QEMU/libvirt/SQLite/Go 版本与健康服务状态。CPU 调频策略从 `cpu*/cpufreq` 读取 driver/available_governors/min/max 与每 CPU governor；`PUT /api/v1/monitor/cpu-policy` 校验 governor 后写入所有 CPU 的 `scaling_governor`，记录事件/审计并立即采样。SQLite 数据库默认 `<dataDir>/monitor.db`（WAL、单连接串行、外键级联、`busy_timeout=5000`），表 `metric_samples`（CPU/内存/网络/磁盘聚合、频率、负载、uptime、每核心/温度 JSON）、`nic_samples`、`disk_samples` 与 `config_snapshots`（脱敏系统配置/CPUPolicy/硬件/OS/软件 JSON + SHA-256 指纹）；后台按 `VIRTAGENT_MONITOR_RETENTION_DAYS`（默认 7 天）清理旧指标、配置快照最多保留 200 条；历史查询按时间桶 SQL 平均降采样。Web 新增“资源监控”页（`#/monitor`）实时轮询 `/monitor/snapshot`，显示摘要卡片、CPU 每核心与主频、内存、CPU 策略设置、硬件/OS、网卡/磁盘表格、4 个 SVG 历史趋势图（CPU/内存/网络/磁盘）、软件服务状态、系统配置与 SQLite 统计、配置快照记录，并支持“立即采样”。
- 安装器（`scripts/virtagent-install`，打包到 `/usr/sbin/virtagent-install`）：提供面向用户的**全英文 Debian 安装器风格全屏 TUI** 交互向导（`whiptail`/newt，蓝底白字、红色高亮选中行与浅灰/青色按钮；全部提示/错误/`--help` 为英文）——Live ISO 启动后由 `virtagent-install-tty1.service`（`ConditionKernelCommandLine=boot=live`）在 tty1 自动启动，`getty@tty1` 通过 drop-in 条件 `!boot=live` 在 Live 环境被抑制、安装后的系统恢复普通登录，串口 ttyS0 保持 getty 登录（未设置/80x24 终端自动补齐尺寸）；Live 引导参数配置 `video=1024x768`/`gfxmode=1024x768` 以较小分辨率显示安装界面。向导全部步骤在 TUI 中完成：目标磁盘菜单（含手动输入设备路径）、BIOS/UEFI 与 MBR/GPT 菜单、自动分区（分区大小输入框与校验弹窗、ext4/xfs/btrfs/vfat 菜单、swap、UEFI ESP）或手动分区/复用已有分区（菜单直接调用 `parted`/`fdisk`/`gdisk`/`sfdisk`，lsblk 查看并用菜单选择已有根/数据/EFI/swap 分区）、主网卡菜单与逐网卡 DHCP/静态 IP/网关/DNS 输入/菜单，完成后执行 `ping -4 -c 1 -W 3 github.com` 并在对话框中显示连通性结果；ping 通后进入 root SSH 公钥来源菜单（GitHub/GitLab/Gitee/Codeberg 用户名或自定义 URL）与输入框，通过 `curl` 下载并校验 OpenSSH 公钥格式、去重后暂存并弹窗显示结果，随后用密码框隐藏输入并二次确认 root 密码，展示摘要对话框（含公钥数量/来源）并用 `Install`/`Cancel` 按钮确认，安装过程显示百分比进度条对话框，完成后显示结果对话框并默认自动重启进入已安装系统（`Rebooting into the installed system in 2 seconds...`；`--no-reboot` 可关闭自动重启留在 Live 环境）。TUI 仅在标准输入/输出为终端、非 `--yes`、非旧管道模式且存在 `whiptail` 时启用；同时保留非交互参数与旧管道纯文本兼容：`--yes --disk ... --boot bios|uefi --layout mbr|gpt --root-size ... --root-fs ext4|xfs|btrfs --data-size rest --data-fs ext4|xfs|btrfs|vfat --swap-size ... --root-password/--root-password-file ... --primary-nic ... --net ... --ssh-key-source github:USER|gitlab:USER|gitee:USER|codeberg:USER|url:https://... --no-reboot`（显式提供 `--ssh-key-source` 时同样要求 ping github.com 成功，否则安装中止）；支持 `--existing-root/--existing-data/--existing-efi/--existing-swap` 复用预先分好的分区。`sfdisk` 按 MiB 对齐生成 MBR/GPT（UEFI 自动 ESP，BIOS+GPT 自动 bios_grub），`mkfs.ext4/xfs/btrfs/vfat` 格式化根/数据分区并写入 UUID fstab，可选 `mkswap`，在 chroot 中 `chpasswd` 设置 root 密码；复制 Debian rootfs（含内核与 initramfs）并安装 GRUB（BIOS i386-pc 或 UEFI x86_64-efi + 可移除 `EFI/BOOT/BOOTX64.EFI`），引导菜单使用 `root=UUID=...` 与 initrd（`/etc/default/grub` 保持后续内核更新一致）。旧的 `virtagent-install <磁盘>`（管道输入 `yes`）兼容为默认单分区 ext4 安装。
- 多网卡配置：安装器检测物理以太网卡（`/sys/class/net/*` type=1，排除 loopback/桥/tap/veth 等虚拟接口），交互模式先选择主网卡再逐网卡询问 DHCP、静态 IPv4/CIDR（可选网关、DNS）或不配置；非交互支持 `--net IFACE:dhcp|none|static,IP/CIDR[,GW[,DNS1;DNS2]]` 与 `--primary-nic IFACE`，未指定网卡默认 DHCP；Debian 目标写入每网卡 NetworkManager keyfile `/etc/NetworkManager/system-connections/10-<iface>.nmconnection`（`[ipv4] method=auto` 或 `method=manual` + `address1=IP/CIDR,GW` + `dns=`，`route-metric=100/200`），主网卡名称写入 `/etc/virtagentos/primary-nic`，主网卡 metric 100、其余网卡 200 以优先默认路由。
- Web 文件目录磁盘空间：`FileService.DiskUsage` 使用 `statfs` 返回当前目录所在文件系统的总/已用/可用字节与百分比，`FileListing` 内嵌 `diskUsage` 并提供 `GET /api/v1/files/usage`；前端文件管理页显示磁盘使用率进度条与告警颜色。
- PCIe 直通：`PCIService` 扫描 `VIRTAGENT_PCI_SYSFS`（默认 `/sys/bus/pci/devices`），过滤 PCI 桥并解析地址、类别、厂商/设备、驱动、IOMMU 组、boot_vga；`GET /api/v1/pci` 与 `virtagent pci list` 提供服务；`VMService.Create` 校验 `pciDevices`（格式、存在、重复、跨 VM 占用冲突）并持久化到 VM 元数据，`vmhost.BuildDomainXML` 生成 `<hostdev mode='subsystem' type='pci' managed='yes'>`；Web 创建表单多选绑定并在 VM 详情展示地址。宿主机需启用 IOMMU 与 VFIO 才能实际启动直通设备。
- 系统更新：Debian 默认 `apt`（Debian 仓库 + 本地/远程 VirtAgentOS APT 仓库 + `unattended-upgrades`）；Web“系统更新”页与 `virtagent-update` zip 脚本保留。

## 12. 面向后续阶段的扩展点

| 阶段 | 扩展方式 |
|---|---|
| P1 管理闭环 | `service` 层新增 SnapshotService、StorageService（配额/扩容/备份）、DeviceService（sysfs/IOMMU/PCI 扫描 + VFIO 绑定）、MetricsService（libvirt 指标轮询/事件）、AlarmService；TaskManager 扩展取消/重试/回滚与多步骤；Auth 扩展 RBAC/服务账号/API Token；新增 `snapshots`、`devices`、`metrics`、`alarms`、`quotas` API 与 Web 页面；libvirt 快照 RPC 已在 go-libvirt 中可用。 |
| P2 AI Agent | 在 API 层之上抽象 `ToolRegistry`（名称、描述、JSON Schema、返回结构、错误说明、危险等级），复用现有服务层与审计/任务；实现模型适配器（外部 OpenAI 兼容接口）、对话/会话存储、工具白名单、只读/确认/自动模式、审批与紧急停止、SSE/WebSocket 执行过程推送；Web 增加对话与工具调用可视化。模型永远不直接访问 Shell/文件系统。 |
| P3 增强规模化 | 引入节点代理与中心控制面（多节点注册/心跳/统一视图/迁移编排）；声明式模板与定时任务、Webhook/事件订阅；指标导出（Prometheus）与日志聚合；截图 OCR/视觉识别与操作录制回放（基于 libvirt 输入事件 + 截图/串口录制）；A/B 升级槽与配置备份恢复、无人值守安装与离线源。 |
