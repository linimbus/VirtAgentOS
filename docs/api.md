# VirtAgentOS REST API 与 CLI 参考（P0）

- Base URL：`http://<host>:8080/api/v1`
- 编码：JSON（图片接口返回 `image/png`；镜像导入支持 `multipart/form-data` 上传）
- 认证：`POST /auth/login` 获取令牌，后续请求使用 `Authorization: Bearer <token>` 或 `va_session` HttpOnly Cookie。
- 公开接口：`GET /health`、`POST /auth/login`、`POST /auth/logout`、静态 Web 资源。
- 错误格式：

```json
{"error":{"code":"not_found","message":"虚拟机 \"demo\" 不存在"}}
```

常见状态码：`400 bad_request`、`401 unauthorized`、`404 not_found`、`409 conflict`、`500 operation_failed`。VNC 开放链接端口校验/绑定失败返回 `409 port_unavailable`。

## 1. 认证

### POST /auth/login
```json
{"username":"admin","password":"virtagent123"}
```
响应 `200`：
```json
{"token":"<base64url>.<sig>","user":{"username":"admin","role":"admin"},"expiresAt":"2026-12-25T23:00:00+08:00"}
```
同时设置 Cookie `va_session`（HttpOnly，24 小时）。

### GET /auth/me （需认证）
```json
{"user":{"username":"admin","role":"admin"}}
```

### POST /auth/logout
清除 `va_session` Cookie。

## 2. 系统

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/health` | 公开健康检查：状态、版本、加速模式、服务项、存储统计 |
| GET | `/system/info` | 健康信息 + 当前配置（不含密码） |
| GET | `/storage` | 存储使用量与虚拟机/镜像计数 |

`/system/info` 的 `settings` 中包含 `vncListen`（QEMU VNC 后端监听地址）与 `vncShareListen`（外部 VNC 开放链接监听地址，默认 `0.0.0.0`），不包含任何密码或 TLS 私钥。

`/health` 响应示例：
```json
{
  "status": "ok",
  "version": "0.1.0",
  "product": "VirtAgentOS",
  "stage": "P0 - Minimal Viable Virtualization Base",
  "accel": "kvm",
  "kvm": true,
  "libvirtVersion": "8.0.0",
  "bridge": "va-br0",
  "dataDir": "/var/lib/virtagentos",
  "services": [
    {"name":"libvirt","ok":true,"message":"libvirt 8.0.0 连接正常"},
    {"name":"kvm","ok":true,"message":"KVM 硬件虚拟化可用"},
    {"name":"network","ok":true,"message":"网桥 va-br0 状态 up，地址 192.168.200.1/24"},
    {"name":"storage","ok":true,"message":"存储使用率正常"}
  ],
  "storage": {
    "path":"/var/lib/virtagentos","totalBytes":1081101176832,"usedBytes":6669987840,
    "availableBytes":1019438833664,"usagePercent":0.62,
    "imagesBytes":0,"disksBytes":0,"imageCount":0,"vmCount":0,"runningVmCount":0
  }
}
```
`status` 为 `ok` 或 `degraded`（例如无 KVM 使用 TCG、libvirt 不可用、存储告警）。

## 3. 虚拟机

VM 对象：
```json
{
  "id":"uuid","name":"demo","description":"","vcpus":1,"memoryMiB":512,
  "diskPath":"/var/lib/virtagentos/disks/<uuid>.qcow2","diskSizeGiB":5,
  "imageId":"","network":"va-br0","mac":"52:54:00:xx:xx:xx","tapName":"tapxxxxxxxx",
  "vncPort":5900,"vncListen":"127.0.0.1","state":"running","stateReason":"",
  "isoPath":"/data/debian.iso","isoFirstBoot":false,
  "serialLog":"/var/lib/virtagentos/serial/<uuid>.log",
  "createdAt":"...","updatedAt":"...","lastError":"",
  "vncShare":{"enabled":false,"port":0,"auth":"none","tls":false,"passwordSet":false},
  "runtime":{"state":"running","active":true,"cpuTimeNs":500000000,"memoryKiB":262144,"maxMemoryKiB":262144,"nrVirtCpu":1,"vncPort":5900}
}
```
`state` 取值：`stopped`、`running`、`paused`、`shutting-down`、`crashed`、`failed`、`unknown`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/vms` | 返回 `{"vms":[...]}`，附加实时 runtime（如 libvirt 可用） |
| POST | `/vms` | 创建虚拟机（异步任务，`202`） |
| GET | `/vms/{idOrName}` | 查询单个虚拟机 |
| DELETE | `/vms/{idOrName}` | 删除虚拟机及其磁盘（运行中会先强制停止） |
| POST | `/vms/{idOrName}/start` | 启动；已在运行返回 `409` |
| POST | `/vms/{idOrName}/stop` | 发送 ACPI 优雅关机；未运行返回 `409` |
| POST | `/vms/{idOrName}/force-stop` | 强制停止（destroy） |
| POST | `/vms/{idOrName}/reboot`（别名 `/restart`） | 重启；未运行返回 `409` |
| GET | `/vms/{idOrName}/console` | VNC 信息：`vncUri`（WebSocket RFB）、`vncWebSocketPath`、`transport`、`proxy`、`host`、`port`、`listen`、`active`、`serialLog` |
| GET | `/vms/{idOrName}/vnc` | 认证 WebSocket → VM VNC 后端（RFB 3.8 双向字节流转发）；非运行/不存在返回 `409`/`404` |
| GET | `/vms/{idOrName}/vnc-share` | 查询外部 VNC 开放链接配置、监听状态、连接地址与 TLS 指纹（`VNCShareInfo`） |
| PUT | `/vms/{idOrName}/vnc-share` | 更新外部 VNC 开放链接配置并立即应用监听；无效配置 `400`，端口冲突/绑定失败 `409 port_unavailable` |
| GET | `/vms/{idOrName}/screenshot` | 返回 PNG 截图（运行中）；否则 `409`/错误 |
| GET | `/vms/{idOrName}/log?tail=65536` | 返回 `{"vm":..., "log":"..."}` 串口日志末尾 |
| POST | `/vms/{idOrName}/eject-iso` | 弹出已挂载 ISO：运行中执行 live eject，并更新持久域定义移除光驱；未挂载返回 `400` |

> `isoPath` / `isoFirstBoot` 仅在创建时指定 ISO 或挂载 ISO 后出现；`isoFirstBoot` 在首次从 ISO 启动成功后清除（`omitempty`）。

`GET /vms/{idOrName}/console` 响应示例（运行中）：
```json
{
  "vmId":"uuid","vmName":"demo","state":"running","active":true,
  "type":"vnc","transport":"websocket-rfb","proxy":true,
  "host":"127.0.0.1:8080","port":5900,
  "vncUri":"ws://127.0.0.1:8080/api/v1/vms/<id>/vnc",
  "vncWebSocketPath":"/api/v1/vms/<id>/vnc",
  "listen":"127.0.0.1","serialLog":"/var/lib/virtagentos/serial/<uuid>.log"
}
```
- VNC 后端（QEMU/libvirt）默认只监听 `127.0.0.1`，Web/API 用户通过 `virtagentd` 的 WebSocket RFB 代理访问。
- WebSocket 升级要求已登录（`va_session` HttpOnly Cookie 或 `Authorization: Bearer <token>`）；浏览器若携带 `Origin`，必须与请求 `Host` 同源，否则返回 `403`。
- 升级成功后使用二进制 WebSocket 帧透明转发 RFB 协议（支持 RFB 3.3/3.7/3.8 握手、键盘 `KeyEvent`、鼠标 `PointerEvent`、滚轮与伪编码 `DesktopSize`）；虚拟机未运行或不存在时不会升级（返回 `409`/`404`）。

### 外部 VNC 开放链接（原生 VNC 客户端代理）

每台虚拟机可独立开启一个由 `virtagentd` 监听的原生 RFB 端口，供 TigerVNC、RealVNC、TightVNC 等外部客户端通过 `vnc://<host>:<port>` 或 `<host>:<port>` 连接。默认关闭；QEMU 的 VNC 后端仍只监听 `127.0.0.1` 自动端口，认证与 TLS 均由代理层完成。

`GET /vms/{idOrName}/vnc-share` 响应示例：
```json
{
  "vmId":"uuid","vmName":"demo","vmState":"running","vmRunning":true,
  "enabled":true,"port":5901,"auth":"password","tls":true,"passwordSet":true,
  "listening":true,"status":"listening",
  "listenAddress":"0.0.0.0:5901","host":"192.168.1.10",
  "connectAddress":"192.168.1.10:5901","vncUri":"vnc://192.168.1.10:5901",
  "tlsFingerprint":"SHA256:13:A2:BD:E3:11:F2:A6:26:FE:0E:2A:2C:6F:55:E1:EC:AC:93:2A:A7:F2:CA:ED:45:89:B8:74:46:AB:9D:A4:B1"
}
```
字段说明：
- `enabled`：总开关，默认 `false`；`port` 为 `1024-65535`，启用时必填，禁用时允许 `0`。
- `auth`：`none`（RFB 安全类型 `None(1)`）或 `password`（经典 VNC 认证：16 字节挑战 + DES，密码最多 8 字节）；`passwordSet` 仅表示已保存密码，密码本身不通过任何 API 返回。
- `tls`：开启后使用 VeNCrypt（RFB 安全类型 `19`，版本 0.2）并在客户端选择子类型后完成 TLS 握手；无认证提供 `X509None(260)`/`TLSNone(257)`，密码认证提供 `X509Vnc(261)`/`TLSVnc(258)`。
- `listening`/`status`：`disabled`（已关闭）、`listening`（监听中且虚拟机运行）、`vm-stopped`（已启用并监听但虚拟机未运行，连接会立即关闭且不发送 RFB 数据）、`starting`（已启用、等待监听）、`error`（监听失败，`error` 字段给出原因）。
- `host`/`connectAddress`/`vncUri`：仅在监听成功时返回；`host` 在监听 `0.0.0.0` 时取请求的 `Host` 主机名。
- `tlsFingerprint`：开启 TLS 时返回自签/配置证书的 SHA-256 指纹（`SHA256:XX:...` 冒号分隔大写十六进制），可用于客户端核对。
- `suggestedPort`：仅当 `port == 0` 时返回，为从 `5900` 起、避开管理 API 端口、其他 VM 已配置端口及当前系统已监听端口的建议端口（Web 表单预填该值）。

`PUT /vms/{idOrName}/vnc-share` 请求示例：
```json
{"enabled":true,"port":5901,"auth":"password","tls":true,"password":"s3cr3t","clearPassword":false}
```
- 省略或空字符串 `password` 表示保持已有密码不变；`clearPassword:true` 清除已保存密码（不能与 `password` 同时提供；密码认证模式下最终必须存在密码）。
- 无认证模式（`auth:"none"`）不接受新密码；可保留已存密码（通过 `clearPassword` 清除）。
- 校验失败返回 `400 bad_request`；端口为管理 API 端口、与其他 VM 已配置端口重复、或系统已有进程监听/绑定失败返回 `409 port_unavailable`。失败时保持原配置、监听和密码不变（自动回滚）。
- 修改成功后立即应用监听（端口/认证/TLS 变更会断开该 VM 已有外部会话）；重启 `virtagentd` 后自动恢复所有已启用 VM 的监听与 TLS 证书。
- 密码单独保存在 `<dataDir>/secrets/vnc-<vmId>`（权限 `0600`），删除虚拟机时同步清理该文件、监听及元数据。
- TLS 证书优先使用环境变量 `VIRTAGENT_VNC_TLS_CERT`/`VIRTAGENT_VNC_TLS_KEY`；未配置时在 `<dataDir>/vnc-tls/server.crt|server.key`（私钥 `0600`）自动生成并复用自签证书（SAN 包含 `localhost`、主机名和本机 IP）。客户端连接自签证书需要信任或忽略校验，并建议核对 `tlsFingerprint`。
- 外部监听地址由 `VIRTAGENT_VNC_SHARE_LISTEN` 控制（默认 `0.0.0.0`）。非 TLS 模式无认证时请注意网络边界，建议仅在受信网络使用或启用 `auth:"password"` 与 `tls:true`。

创建请求：
```json
{
  "name":"demo",
  "description":"optional",
  "vcpus":1,
  "memoryMiB":512,
  "diskSizeGiB":5,
  "imageId":"",
  "isoPath":"/data/debian.iso",
  "network":"va-br0",
  "pciDevices":["0000:01:00.0","0000:02:00.0"]
}
```
- `name`：`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`，唯一。
- `pciDevices`（可选）：要直通给虚拟机的 PCI/PCIe 设备地址数组（`0000:01:00.0` 或 `01:00.0`，后端规范化为 `dddd:bb:ss.f`）。设备必须存在于 `GET /api/v1/pci` 的可直通列表中（不存在/PCI 桥/格式非法/重复选择会拒绝），且同一 PCI 设备不能已被其他虚拟机绑定。创建后 VM 对象保存 `pciDevices`，libvirt XML 为每个设备生成 `<hostdev mode='subsystem' type='pci' managed='yes'>` 与 source address；宿主机需开启 IOMMU/VFIO 才能成功启动。
- `isoPath`（可选）：首次启动挂载的 ISO 镜像，必须位于受管文件根目录 `/data` 下（支持绝对 `/data/...` 或相对路径），扩展名 `.iso`，且不能是符号链接或指向 `/data` 之外；非法路径在创建任务中失败并返回“ISO 镜像无效”。创建后 VM 记录 `isoPath` 与 `isoFirstBoot:true`，libvirt 域 boot order 为 `cdrom` 优先、`hd` 次之。首次 `start` 成功后会立即把持久（inactive）域定义切换为 `hd` 优先、`cdrom` 次之并清除 `isoFirstBoot`，因此安装完成后的重启/再次启动从磁盘引导，同时 ISO 仍保持挂载，直到调用 `POST /vms/{id}/eject-iso`。
- `GET /api/v1/isos` 返回 `{"root":"/data","isos":[{"name":"...","path":"/data/...","size":...,"modTime":"..."}]}`，列出 `/data` 下可用的 `.iso` 文件供 Web 创建表单选择。
- 新建虚拟机默认 `vncShare: {"enabled":false,"port":0,"auth":"none","tls":false,"passwordSet":false}`。
- `vcpus` 默认 1（1–64）；`memoryMiB` 默认 512（128–1048576）；`diskSizeGiB` 默认 5（1–65536）。
- 提供 `imageId`（镜像 ID 或名称）时磁盘以该镜像为 backing file，`diskSizeGiB` 不得小于镜像虚拟容量。
- 创建成功响应：`202` + `Location: /api/v1/tasks/<taskId>`：
```json
{"taskId":"uuid","task":{"id":"uuid","type":"vm.create","status":"queued","progress":0,"resourceType":"vm","resourceName":"demo","createdAt":"...","steps":[...]}}
```
任务结果 `task.result` 即创建后的 VM 对象；`task.resourceId` 为 VM ID。

## 4. 镜像

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/images` | `{"images":[...]}`（含 `references` 虚拟机引用） |
| POST | `/images/import` | 导入 qcow2（异步任务，`202`） |
| GET | `/images/{idOrName}` | 镜像详情 |
| POST | `/images/{idOrName}/verify` | `qemu-img check -U` + SHA-256 校验，返回 `ok/checksumOk/qemuImgCheck/details` |
| DELETE | `/images/{idOrName}` | 删除镜像；仍被引用时返回 `409` 并列出引用虚拟机 |

导入方式一（上传，CLI/Web）：`multipart/form-data` 字段 `file`（必填）、`name`、`description`。
导入方式二（本地路径，管理员）：`application/json` `{"sourcePath":"/path/to/image.qcow2","name":"...","description":"..."}`（复制并保留源文件）。

镜像对象：
```json
{
  "id":"uuid","name":"base","format":"qcow2","path":"/var/lib/virtagentos/images/<uuid>.qcow2",
  "sizeBytes":123456,"virtualSizeBytes":1073741824,"sha256":"...",
  "description":"","createdAt":"...","verifiedAt":"...","verificationState":"ok",
  "references":[{"vmId":"...","vmName":"demo","state":"stopped"}]
}
```

## 4b. 文件管理（仅 `/data`）

Web 文件管理 API 的根目录默认为 `/data`（可由环境变量 `VIRTAGENT_FILE_ROOT` 覆盖用于开发/测试，但同样强制锁定在该目录内）。所有路径均为相对 `/data` 的相对路径（空字符串表示根目录）；绝对路径、`\`、NUL、任何 `..` 段、符号链接及解析后逃逸出根目录的路径一律拒绝：非法路径返回 `400 invalid_path`，符号链接或越界返回 `403 forbidden_path`，不存在返回 `404`。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/files?path=<相对目录>` | 列出目录：返回 `{"root":"/data","path":"","parent":"","entries":[{"name","path","isDir","isSymlink","size","modTime"}],"diskUsage":{"path":"/data","totalBytes":N,"usedBytes":N,"availableBytes":N,"usagePercent":P}}` |
| GET | `/files/usage?path=<相对目录>` | 返回该目录所在文件系统的磁盘空间使用情况（`path/totalBytes/usedBytes/availableBytes/usagePercent`）；路径校验与文件列表一致 |
| POST | `/files/upload?path=<相对目录>`（或 multipart 字段 `path`） | `multipart/form-data`，一个或多个 `file` 字段；同名普通文件以临时文件原子覆盖，目录/符号链接目标拒绝；返回 `201` + `{"uploaded":[...],"count":N,"path":"..."}` |
| GET | `/files/download?path=<相对文件>` | 下载普通文件，返回 `Content-Disposition: attachment`，支持 Range；目录/符号链接拒绝 |
| POST | `/files/mkdir` | `{"path":"sub/dir"}`，递归创建目录；已存在返回 `400` |
| POST | `/files/rename` | `{"from":"a.txt","to":"dir/b.txt"}`，目标已存在返回 `400` |
| DELETE | `/files?path=<相对路径>` | 删除文件或目录（目录递归删除）；禁止删除根目录 `/data`（`400`） |
| GET | `/isos` | 递归列出 `/data` 下的 `.iso` 文件（跳过符号链接，最多 4 层子目录） |

- 上传/新建/重命名/删除/下载均写入审计（`file.upload`、`file.mkdir`、`file.rename`、`file.delete`、`file.download`）。
- 上传大小不设固定上限（受宿主机磁盘与网络限制），采用临时文件 + fsync + rename 原子落盘。
- `/system/info` 的 `settings.fileRoot` 返回当前实际受管文件根目录。
- 安装器网络/账号配置通过 `virtagent-install` 完成（非 REST API）：`--net IFACE:dhcp|none|static,IP/CIDR[,GW[,DNS1;DNS2]]` 可重复，`--primary-nic IFACE` 指定主网卡（写入 `/etc/virtagentos/primary-nic`，NetworkManager keyfile `route-metric` 100 优先于其他网卡 200）；交互模式下先选择主网卡再逐网卡提示 DHCP/静态/不配置；`--root-password`/`--root-password-file` 设置目标系统 root 密码（交互模式隐藏输入并二次确认），安装完成后默认自动重启（`--no-reboot` 可关闭）。

## 5. 网络

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/networks` | 返回 `bridges`、`interfaces`、`checks` |
| POST | `/networks` | 创建/确保网桥：`{"name":"va-br1","cidr":"192.168.201.1/24"}` |
| DELETE | `/networks/{name}` | 删除非默认且无成员绑定的网桥 |
| GET | `/pci` | 列出可直通 PCI/PCIe 设备及 `iommuEnabled`/`vfioAvailable`（需认证） |

`GET /pci` 响应示例：
```json
{
  "devices":[
    {"address":"0000:01:00.0","domain":"0000","bus":"01","slot":"00","function":"0",
     "classCode":"0x030000","className":"VGA compatible controller (GPU)",
     "vendorId":"0x10de","vendorName":"NVIDIA","deviceId":"0x2204",
     "driver":"nvidia","iommuGroup":12,"bootVga":true}
  ],
  "iommuEnabled":true,
  "vfioAvailable":true
}
```
- 设备从 `VIRTAGENT_PCI_SYSFS`（默认 `/sys/bus/pci/devices`）扫描，PCI 桥（base class `0x06`）被过滤；`VFIOAvailable` 检查 `VIRTAGENT_VFIO_DEVICE`（默认 `/dev/vfio/vfio`）。
- CLI：`virtagent pci list` 列出设备；`virtagent vm create --name N --pci 0000:01:00.0,0000:02:00.0` 绑定直通设备；`virtagent vm get N` 显示 PCI 直通地址。

`GET /networks` 响应示例：
```json
{
  "bridges":[
    {"name":"va-br0","state":"up","mac":"...","addresses":["192.168.200.1/24"],
     "cidr":"192.168.200.1/24","members":["tapxxxxxxxx"],"managed":true}
  ],
  "interfaces":[{"name":"va-br0","type":"bridge","state":"up","addresses":["192.168.200.1/24"]}],
  "checks":[{"name":"bridge:va-br0","ok":true,"message":"状态 up，地址 [192.168.200.1/24]"}]
}
```

## 6. 任务、事件、审计

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/tasks?limit=100` | 任务列表，按创建时间倒序 |
| GET | `/tasks/{id}` | 任务详情（状态、进度、步骤、错误、结果） |
| POST | `/tasks/{id}/cancel` | 请求取消（通过 context 取消，执行函数返回后状态变为 `cancelled`） |
| GET | `/events?limit=100` | 事件列表（`vm.created`、`vm.started`、`vm.crashed`、`task.failed`、`network.bridge.created` 等） |
| GET | `/audit?limit=100` | 审计记录列表（操作者、动作、资源、参数、结果、错误、时间） |

## 7. 系统在线更新

在线更新通过 `virtagentd` 提供的 REST API 与 Web“系统更新”页面管理；实际下载/校验/备份/应用/回退/重启由目标系统上的 shell 脚本 `/usr/libexec/virtagentos/virtagent-update` 自动完成，HTTPS 下载由随系统发布的静态工具 `/usr/bin/virtagent-fetch` 完成（使用系统 CA 信任链）。更新前默认校验源 `index.json` 与包 SHA-256；更新包覆盖完整 rootfs 文件树（含内核与 `/lib/modules`），排除运行时数据目录。

### 更新源格式

更新源为一个 HTTP/HTTPS 文件服务器目录，根目录提供 `index.json`，例如 `http://192.168.1.10/virtagentos/updates/index.json`：

```json
{
  "formatVersion": 1,
  "product": "VirtAgentOS",
  "latest": "0.2.0",
  "versions": [
    {
      "version": "0.2.0",
      "file": "virtagentos-0.2.0-x86_64-update.zip",
      "sha256": "<64位十六进制 SHA-256>",
      "size": 75939645,
      "releasedAt": "2026-12-25T10:17:09Z",
      "notes": "更新说明"
    },
    {
      "version": "0.1.0",
      "file": "virtagentos-0.1.0-x86_64-update.zip",
      "sha256": "...",
      "size": 75939679
    }
  ]
}
```
- 索引中 `product` 必须为 `VirtAgentOS`，`version` 仅允许 `[A-Za-z0-9._+-]`，`file` 为不含路径的 `.zip` 文件名，`sha256` 必填；`latest` 由服务端按版本号最大值计算。
- 更新包 zip 包含两个成员：`manifest.json` 与 `rootfs.tar.gz`。`manifest.json` 示例：
```json
{
  "formatVersion": 1,
  "product": "VirtAgentOS",
  "version": "0.2.0",
  "buildTime": "2026-12-25T10:17:09Z",
  "rootfs": "rootfs.tar.gz",
  "kernel": "boot/vmlinuz",
  "fileCount": 2084,
  "files": [
    {"path": "boot/vmlinuz", "sha256": "..."},
    {"path": "usr/bin/virtagentd", "sha256": "..."},
    {"path": "usr/bin/virtagent-fetch", "sha256": "..."},
    {"path": "usr/sbin/virtagent-install", "sha256": "..."},
    {"path": "usr/libexec/virtagentos/virtagent-update", "sha256": "..."}
  ]
}
```
  Debian 场景的系统更新优先使用 apt（Debian 源 + VirtAgentOS APT 仓库）；Web 更新页与 `virtagent-update` zip 更新脚本仍保留用于兼容自定义更新源。`rootfs.tar.gz` 为完整系统文件树（排除运行时数据目录与 `/data`），`manifest.json` 关键文件列表包含 `boot/vmlinuz`、`/etc/virtagentos/version`、核心二进制、`usr/sbin/virtagent-install` 与更新脚本。
- 更新成功后更新 `<root>/etc/virtagentos/version`（默认 `/etc/virtagentos/version`）；`/health` 的 `version` 与更新状态中的 `runningVersion`/`installedVersion` 由此区分重启前后版本。

### 端点

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/system/update` | 查询运行/已安装版本、更新源配置、最近操作、历史、本地备份、缓存的可选版本列表及 `indexError` |
| PUT | `/system/update/config` | 保存更新源配置：`{"sourceUrl":"http://host/updates/","autoReboot":true}`；仅允许 `http://`/`https://`，保存后清空索引缓存 |
| POST | `/system/update/check` | 强制获取并校验更新源 `index.json`（请求体可为 `{}` 或同时携带 `sourceUrl`/`autoReboot` 先保存）；源不可达/格式错误返回 `502 update_source_error` |
| POST | `/system/update/apply` | 启动升级任务：`{"version":"0.2.0"}`（省略或 `"latest"` 取最新），返回 `202` + `taskId`（任务类型 `system.update`） |
| POST | `/system/update/rollback` | 启动回退任务：`{"version":"0.1.0","localBackup":false}`；`localBackup:true` 只用本地备份，`false` 优先从更新源下载目标版本包（支持跨版本回退/降级），源不可用或版本缺失时回退到本地备份；返回 `202` + `taskId`（任务类型 `system.rollback`） |

`GET /system/update` 响应示例：
```json
{
  "runningVersion": "0.1.0",
  "installedVersion": "0.2.0",
  "sourceUrl": "http://192.168.1.10/virtagentos/updates/",
  "autoReboot": true,
  "busy": false,
  "updateRoot": "/",
  "rebootRequired": true,
  "lastOperation": {
    "id": "upd-20261225-101709-1234",
    "action": "apply",
    "status": "success",
    "fromVersion": "0.1.0",
    "toVersion": "0.2.0",
    "stage": "done",
    "message": "更新成功，系统将在 5 秒后自动重启以完成更新",
    "error": "",
    "sourceUrl": "http://192.168.1.10/virtagentos/updates/",
    "package": "virtagentos-0.2.0-x86_64-update.zip",
    "backupDir": "/var/lib/virtagentos/updates/backups/0.1.0-20261225-101709",
    "rolledBack": false,
    "rebootRequired": true,
    "rebootSimulated": false,
    "rebootDelaySeconds": 5,
    "startedAt": "2026-12-25T10:17:09Z",
    "finishedAt": "2026-12-25T10:17:16Z"
  },
  "history": [ /* 最近 50 条操作，字段同上 */ ],
  "backups": [
    {"id": "0.1.0-20261225-101709", "fromVersion": "0.1.0", "toVersion": "0.2.0",
      "createdAt": "2026-12-25T10:17:09Z", "action": "apply", "existingCount": 6, "addedCount": 800, "path": "0.1.0-20261225-101709"}
  ],
  "available": [
    {"version": "0.2.0", "file": "virtagentos-0.2.0-x86_64-update.zip", "sha256": "...",
      "size": 75939645, "releasedAt": "...", "notes": "...", "current": false, "installed": true},
    {"version": "0.1.0", "file": "...", "current": true, "installed": false}
  ],
  "latest": "0.2.0"
}
```
- `autoReboot` 默认 `true`：脚本成功应用后先写入成功状态并在后台延迟约 5 秒执行 `reboot`（`VIRTAGENT_UPDATE_REBOOT_DELAY` 可调），任务在重启前已以成功返回；关闭时脚本加 `--no-reboot`，只提示手动重启。无论开关如何，`lastOperation.message` 与 Web 页面均会明确提示重启。
- 脚本在修改任何文件前把将被覆盖的已有文件备份为 `<dataDir>/updates/backups/<fromVersion>-<时间>/files.tar.gz`，并记录新增文件列表 `added.list` 与 `meta.json`；应用任何阶段失败（解压/校验/复制/替换/安装后校验）都会自动从该备份恢复并删除新增文件，状态记为 `status:"failed"`、`rolledBack:true`、`error` 包含失败原因与“已自动回滚到版本 X”，API 任务失败并在事件流写入 `system.update.failed`；Web 页面显示红色错误提示。
- 回退同样先对当前文件做安全备份再恢复目标备份（或安装目标版本包），成功后记录 `action:"rollback"` 并提示/触发重启。回退失败也会自动恢复操作前的当前版本。
- 并发：同一时间只允许一个升级/回退任务（`busy=true`，再次提交返回 `409 update_busy`）；更新/回退任务不可取消（任务取消接口返回错误），以避免在应用中途终止脚本。
- 错误码：配置/版本无效 `400 bad_request`；版本在源和本地备份均不存在 `404 not_found`；版本已安装/回退冲突/任务进行中 `409 conflict` 或 `update_busy`；源检查失败 `502 update_source_error`；更新失败的错误信息在对应 task 的 `status:"failed"` / `error` 以及更新状态 `lastOperation.error` 中返回。
- 开发/验证环境可通过 `VIRTAGENT_UPDATE_ROOT` 将更新根目录指向沙箱（WSL `dev-deploy.sh` 默认 `/var/lib/virtagentos/update-root`，避免更新测试覆盖开发宿主）；目标系统默认 `/`。`updateRoot` 字段显示当前生效值。

## 8. CLI 速查

```bash
virtagent [--server http://127.0.0.1:8080] [--json] <命令>

virtagent login -u admin -p virtagent123
virtagent system health
virtagent vm list
virtagent vm create --name demo --vcpus 1 --memory 512 --disk 5G [--image base] [--network va-br0]
virtagent vm get demo
virtagent vm start|stop|force-stop|reboot|restart demo
virtagent vm console demo          # 打印 WebSocket RFB 控制台地址、后端监听与串口日志
virtagent vm screenshot demo -o demo.png
virtagent vm log demo --tail 8192
virtagent vm delete demo
virtagent image list
virtagent image import ./image.qcow2 --name base --desc "描述"
virtagent image verify base
virtagent image delete base
virtagent network list
virtagent network create --name va-br1 --cidr 192.168.201.1/24
virtagent network delete va-br1
virtagent task list | get <id> | cancel <id>
virtagent system storage | events | audit
```

- 全局 `--json` 可放在命令行任意位置，输出完整 JSON。
- CLI 令牌保存于 `~/.config/virtagent/token`；可用环境变量 `VIRTAGENT_TOKEN`、`VIRTAGENT_SERVER`、`VIRTAGENT_PASSWORD` 覆盖。
