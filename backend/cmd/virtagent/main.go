// virtagent is the unified command line interface for VirtAgentOS.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"virtagentos/internal/agentclient"
	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

type globals struct {
	server  string
	token   string
	jsonOut bool
}

var g globals

func main() {
	os.Exit(run(os.Args[1:]))
}

func usage() {
	fmt.Print(`VirtAgentOS 命令行工具 (virtagent) 0.1.0

用法:
  virtagent [--server URL] [--json] [--token TOKEN] <命令> [参数...]

全局选项:
  --server URL    管理服务地址 (默认 http://127.0.0.1:8080，或环境变量 VIRTAGENT_SERVER)
  --token TOKEN   API 令牌 (默认读取 ~/.config/virtagent/token)
  --json          输出机器可读的 JSON

认证:
  login -u <用户> -p <密码>        登录并保存令牌
  whoami                          查看当前用户

虚拟机:
  vm list | ls                    列出虚拟机
  vm create --name N [--vcpus 1] [--memory 512] [--max-memory M] [--disk 5G] [--image ID] [--iso /data/x.iso] [--network va-br0] [--pci 0000:01:00.0,...] [--desc D]
            [--firmware bios|uefi] [--cpu-mode MODE] [--cpu-model MODEL] [--cpu-sockets N --cpu-cores N --cpu-threads N]
            [--disk-spec SPEC ...] [--nic SPEC ...] [--boot-order hd,cdrom,network] [--boot-menu] [--autostart]
            [--vnc-listen IP] [--vnc-port PORT] [--vnc-password PW] [--video-model MODEL] [--video-memory KB] [--video-heads N]
            [--usb] [--tablet] [--usb-device VENDOR:PRODUCT ...]
            [--cloud-init] [--cloud-init-user U] [--cloud-init-password PW] [--cloud-init-hostname H] [--cloud-init-ssh-key KEY ...]
  vm update <名称|ID> [--desc D] [--vcpus N] [--memory M] [--max-memory M] [--firmware bios|uefi] [--cpu-mode MODE] [--cpu-model MODEL]
            [--cpu-sockets/cores/threads N] [--boot-order ...] [--boot-menu=BOOL] [--autostart=BOOL] [--iso PATH]
            [--vnc-listen IP] [--vnc-port PORT] [--vnc-password PW] [--clear-vnc-password]
            [--video-model MODEL] [--video-memory KB] [--video-heads N] [--usb=BOOL] [--tablet=BOOL] [--usb-device V:P ...]
            [--resize-disk INDEX=10G] [--add-disk-spec SPEC] [--remove-disk INDEX] [--nic SPEC ...]
            [--cloud-init] [--cloud-init-user U] [--cloud-init-password PW] [--cloud-init-hostname H] [--cloud-init-ssh-key KEY ...] [--clear-cloud-init-password]
  vm clone <源名称|ID> --name <新名称> [--desc 描述]
                                  离线克隆虚拟机（运行中先自动停止，克隆完成后自动重新启动源虚拟机）
  vm get <名称|ID>                查看虚拟机详情
  vm start|stop|force-stop|reboot|restart <名称|ID>
  vm eject-iso <名称|ID>          弹出虚拟机挂载的 ISO 镜像
  vm snapshot list <名称|ID>
  vm snapshot create <名称|ID> --name NAME [--desc D]
  vm snapshot revert <名称|ID> --name NAME
  vm snapshot delete <名称|ID> --name NAME
  vm delete <名称|ID>             删除虚拟机及其磁盘
  vm console <名称|ID>            查看 VNC 控制台地址
  vm screenshot <名称|ID> [-o 文件.png]
  vm log <名称|ID> [--tail 65536] 查看串口日志

镜像:
  image list                      列出 qcow2 镜像
  image import <文件路径> [--name 名称] [--desc 描述]
  image get <ID|名称>
  image verify <ID|名称>          校验完整性与 SHA-256
  image delete <ID|名称>          删除镜像（检查引用关系）

网络:
  network list                    查看网桥、接口与连通性检查
  network create --name <名称> --cidr <网关CIDR>
  network delete <名称>

PCI 直通:
  pci list                        列出可直通 PCI/PCIe 设备（GPU/网卡/存储等）

任务与系统:
  task list | get <ID> | cancel <ID>
  system health | storage | events | audit
`)
}

func run(args []string) int {
	g.server = os.Getenv("VIRTAGENT_SERVER")
	if g.server == "" {
		g.server = "http://127.0.0.1:8080"
	}
	g.token = os.Getenv("VIRTAGENT_TOKEN")
	filtered := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--json":
			g.jsonOut = true
		case a == "--server" && i+1 < len(args):
			i++
			g.server = args[i]
		case strings.HasPrefix(a, "--server="):
			g.server = strings.TrimPrefix(a, "--server=")
		case a == "--token" && i+1 < len(args):
			i++
			g.token = args[i]
		case strings.HasPrefix(a, "--token="):
			g.token = strings.TrimPrefix(a, "--token=")
		default:
			filtered = append(filtered, a)
		}
	}
	if len(filtered) == 0 || filtered[0] == "help" || filtered[0] == "-h" || filtered[0] == "--help" {
		usage()
		return 0
	}
	if g.token == "" {
		if b, err := os.ReadFile(tokenFile()); err == nil {
			g.token = strings.TrimSpace(string(b))
		}
	}
	c := agentclient.New(g.server, g.token)
	cmd := filtered[0]
	rest := filtered[1:]
	var err error
	switch cmd {
	case "login":
		err = cmdLogin(c, rest)
	case "whoami":
		err = cmdWhoami(c)
	case "vm":
		err = cmdVM(c, rest)
	case "image", "images":
		err = cmdImage(c, rest)
	case "network", "net":
		err = cmdNetwork(c, rest)
	case "pci":
		err = cmdPCI(c, rest)
	case "task", "tasks":
		err = cmdTask(c, rest)
	case "system", "sys":
		err = cmdSystem(c, rest)
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q\n\n", cmd)
		usage()
		return 2
	}
	if err != nil {
		if g.jsonOut {
			b, _ := json.MarshalIndent(map[string]any{"error": map[string]any{"message": err.Error()}}, "", "  ")
			fmt.Fprintln(os.Stderr, string(b))
		} else {
			fmt.Fprintln(os.Stderr, "错误:", err.Error())
		}
		return 1
	}
	return 0
}

func tokenFile() string {
	if v := os.Getenv("VIRTAGENT_TOKEN_FILE"); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "virtagent", "token")
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func output(v any) {
	if g.jsonOut {
		printJSON(v)
	}
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

func parseFlags(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return err
	}
	return nil
}

func humanTaskProgress(t *model.Task) {
	if g.jsonOut {
		return
	}
	fmt.Fprintf(os.Stderr, "任务 %s [%s] %d%% %s\n", t.ID[:8], t.Status, t.Progress, t.Message)
}

func waitTask(c *agentclient.Client, id string) (*model.Task, error) {
	lastProgress := -1
	lastStatus := ""
	for {
		var t model.Task
		if err := c.DoJSON(http.MethodGet, "/tasks/"+url.PathEscape(id), nil, &t); err != nil {
			return nil, err
		}
		if !g.jsonOut && (t.Progress != lastProgress || t.Status != lastStatus) {
			humanTaskProgress(&t)
			lastProgress = t.Progress
			lastStatus = t.Status
		}
		switch t.Status {
		case model.TaskSucceeded:
			return &t, nil
		case model.TaskFailed, model.TaskCancelled:
			msg := t.Error
			if msg == "" {
				msg = t.Message
			}
			return &t, fmt.Errorf("%s", msg)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

// ---------- auth ----------

func cmdLogin(c *agentclient.Client, args []string) error {
	fs := newFlagSet("login")
	user := fs.String("u", "admin", "用户名")
	pass := fs.String("p", "", "密码")
	server := fs.String("server", "", "服务地址")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *server != "" {
		c.Server = strings.TrimRight(*server, "/")
	}
	if *pass == "" {
		*pass = os.Getenv("VIRTAGENT_PASSWORD")
	}
	if *pass == "" {
		return fmt.Errorf("请通过 -p 或环境变量 VIRTAGENT_PASSWORD 提供密码")
	}
	var resp struct {
		Token     string     `json:"token"`
		User      model.User `json:"user"`
		ExpiresAt string     `json:"expiresAt"`
	}
	if err := c.DoJSON(http.MethodPost, "/auth/login", map[string]string{"username": *user, "password": *pass}, &resp); err != nil {
		return err
	}
	tf := tokenFile()
	if err := os.MkdirAll(filepath.Dir(tf), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tf, []byte(resp.Token), 0o600); err != nil {
		return err
	}
	if g.jsonOut {
		printJSON(resp)
	} else {
		fmt.Printf("已登录为 %s (%s)，令牌已保存到 %s\n", resp.User.Username, resp.User.Role, tf)
	}
	return nil
}

func cmdWhoami(c *agentclient.Client) error {
	var resp struct {
		User model.User `json:"user"`
	}
	if err := c.DoJSON(http.MethodGet, "/auth/me", nil, &resp); err != nil {
		return err
	}
	if g.jsonOut {
		printJSON(resp)
	} else {
		fmt.Printf("用户: %s\n角色: %s\n", resp.User.Username, resp.User.Role)
	}
	return nil
}

// ---------- VM ----------

func cmdVM(c *agentclient.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少 vm 子命令 (list/create/update/clone/get/start/stop/force-stop/reboot/delete/console/screenshot/log/snapshot)")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		var resp struct {
			VMs []model.VM `json:"vms"`
		}
		if err := c.DoJSON(http.MethodGet, "/vms", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		if len(resp.VMs) == 0 {
			fmt.Println("暂无虚拟机")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tSTATE\tVCPU\tMEM(MiB)\tDISK(GiB)\tNETWORK\tVNC")
		for _, vm := range resp.VMs {
			vnc := "-"
			if vm.VNCPort > 0 {
				vnc = fmt.Sprintf("%d", vm.VNCPort)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%d\t%s\t%s\n", vm.Name, vm.ID, vm.State, vm.VCPUs, vm.MemoryMiB, vm.DiskSizeGiB, vm.Network, vnc)
		}
		return w.Flush()
	case "get", "show":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm get <名称|ID>")
		}
		var vm model.VM
		if err := c.DoJSON(http.MethodGet, "/vms/"+url.PathEscape(rest[0]), nil, &vm); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(vm)
			return nil
		}
		printVMDetail(vm)
		return nil
	case "create":
		return cmdVMCreate(c, rest)
	case "update", "edit":
		return cmdVMUpdate(c, rest)
	case "clone":
		return cmdVMClone(c, rest)
	case "snapshot", "snapshots", "snap":
		return cmdVMSnapshot(c, rest)
	case "start", "stop", "force-stop", "reboot", "restart":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm %s <名称|ID>", sub)
		}
		action := sub
		if sub == "restart" {
			action = "reboot"
		}
		var vm model.VM
		if err := c.DoJSON(http.MethodPost, "/vms/"+url.PathEscape(rest[0])+"/"+action, nil, &vm); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(vm)
		} else {
			fmt.Printf("虚拟机 %s 当前状态: %s\n", vm.Name, vm.State)
		}
		return nil
	case "eject-iso":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm eject-iso <名称|ID>")
		}
		var vm model.VM
		if err := c.DoJSON(http.MethodPost, "/vms/"+url.PathEscape(rest[0])+"/eject-iso", nil, &vm); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(vm)
		} else {
			fmt.Printf("已弹出虚拟机 %s 的 ISO 镜像\n", vm.Name)
		}
		return nil
	case "delete", "rm":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm delete <名称|ID>")
		}
		var resp map[string]any
		if err := c.DoJSON(http.MethodDelete, "/vms/"+url.PathEscape(rest[0]), nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
		} else {
			fmt.Printf("已删除虚拟机 %s\n", rest[0])
		}
		return nil
	case "console":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm console <名称|ID>")
		}
		var ci map[string]any
		if err := c.DoJSON(http.MethodGet, "/vms/"+url.PathEscape(rest[0])+"/console", nil, &ci); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(ci)
		} else {
			uri, _ := ci["vncUri"].(string)
			if uri == "" {
				fmt.Printf("虚拟机未运行或尚未分配 VNC 端口 (状态: %v)\n", ci["state"])
			} else {
				fmt.Printf("VNC 控制台 (WebSocket RFB): %s\nVNC 后端: %v:%v\n串口日志: %v\n", uri, ci["listen"], ci["port"], ci["serialLog"])
			}
		}
		return nil
	case "screenshot":
		return cmdVMScreenshot(c, rest)
	case "log", "logs":
		var tail int64 = 65536
		var pos []string
		for i := 0; i < len(rest); i++ {
			a := rest[i]
			if (a == "--tail" || a == "-tail") && i+1 < len(rest) {
				i++
				tail, _ = strconv.ParseInt(rest[i], 10, 64)
				continue
			}
			if strings.HasPrefix(a, "--tail=") {
				tail, _ = strconv.ParseInt(strings.TrimPrefix(a, "--tail="), 10, 64)
				continue
			}
			pos = append(pos, a)
		}
		if len(pos) < 1 {
			return fmt.Errorf("用法: virtagent vm log <名称|ID> [--tail 65536]")
		}
		var resp struct {
			VM  string `json:"vm"`
			Log string `json:"log"`
		}
		path := fmt.Sprintf("/vms/%s/log?tail=%d", url.PathEscape(pos[0]), tail)
		if err := c.DoJSON(http.MethodGet, path, nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
		} else {
			if resp.Log == "" {
				fmt.Println("（暂无串口输出）")
			} else {
				fmt.Print(resp.Log)
			}
		}
		return nil
	default:
		return fmt.Errorf("未知 vm 子命令 %q", sub)
	}
}

func printVMDetail(vm model.VM) {
	rt := ""
	if vm.Runtime != nil {
		rt = fmt.Sprintf("运行中=%v CPU时间=%.1fs 内存占用=%d MiB", vm.Runtime.Active, float64(vm.Runtime.CPUTimeNs)/1e9, vm.Runtime.MemoryKiB/1024)
	}
	fmt.Printf("名称:       %s\nID:         %s\n状态:       %s", vm.Name, vm.ID, vm.State)
	if vm.StateReason != "" {
		fmt.Printf(" (%s)", vm.StateReason)
	}
	fmt.Printf("\n描述:       %s\nvCPU:       %d\n内存:       %d MiB\n磁盘:       %d GiB (%s)\n基础镜像:   %s\nISO 镜像:   %s\nPCI 直通:   %s\n网络:       %s\nMAC/TAP:    %s / %s\nVNC 端口:   %d\n创建时间:   %s\n",
		vm.Description, vm.VCPUs, vm.MemoryMiB, vm.DiskSizeGiB, vm.DiskPath, orDash(vm.ImageID), orDash(vm.ISOPath), orDash(strings.Join(vm.PCIDevices, ", ")), vm.Network, vm.MAC, vm.TapName, vm.VNCPort,
		vm.CreatedAt.Format("2006-01-02 15:04:05"))
	fw := vm.Firmware
	if fw == "" {
		fw = "bios"
	}
	maxMem := vm.MaxMemoryMiB
	if maxMem < vm.MemoryMiB {
		maxMem = vm.MemoryMiB
	}
	fmt.Printf("固件/内存:  %s · 当前 %d MiB / 最大 %d MiB\n", fw, vm.MemoryMiB, maxMem)
	if vm.CPUMode != "" || vm.CPUModel != "" || vm.CPUSockets > 0 {
		fmt.Printf("CPU 配置:   mode=%s model=%s topology=%dx%dx%d\n", orDash(vm.CPUMode), orDash(vm.CPUModel), vm.CPUSockets, vm.CPUCores, vm.CPUThreads)
	}
	if len(vm.BootOrder) > 0 || vm.BootMenu {
		fmt.Printf("引导:       顺序=%s 启动菜单=%v\n", orDash(strings.Join(vm.BootOrder, ",")), vm.BootMenu)
	}
	if len(vm.Disks) > 0 {
		for i, d := range vm.Disks {
			fmt.Printf("磁盘 %d:     %s %d GiB %s/%s cache=%s io=%s discard=%s readonly=%v path=%s\n", i, d.TargetDev, d.SizeGiB, d.Format, d.Bus, orDash(d.Cache), orDash(d.IO), orDash(d.Discard), d.Readonly, d.Path)
		}
	}
	if len(vm.NICs) > 0 {
		for i, n := range vm.NICs {
			fmt.Printf("网卡 %d:     %s model=%s mac=%s tap=%s\n", i, n.Network, n.Model, n.MAC, n.TapName)
		}
	}
	fmt.Printf("显示/VNC:   显卡=%s 显存=%d KiB 显示器=%d · VNC listen=%s port=%d 密码=%v\n", orDash(vm.VideoModel), vm.VideoMemoryKB, vm.VideoHeads, orDash(vm.VNCListen), vm.VNCStaticPort, vm.VNCPasswordSet)
	if vm.USBEnabled || vm.InputTablet || len(vm.USBDevices) > 0 {
		fmt.Printf("USB/输入:   控制器=%v tablet=%v 设备=%s\n", vm.USBEnabled, vm.InputTablet, orDash(fmt.Sprintf("%v", vm.USBDevices)))
	}
	if vm.CloudInit != nil {
		fmt.Printf("cloud-init: 启用=%v 主机名=%s 用户=%s 密码=%v 公钥=%d seed=%s\n", vm.CloudInit.Enabled, orDash(vm.CloudInit.Hostname), orDash(vm.CloudInit.Username), vm.CloudInit.PasswordSet, len(vm.CloudInit.SSHKeys), orDash(vm.CloudInit.SeedPath))
	}
	if len(vm.Snapshots) > 0 {
		names := []string{}
		for _, sn := range vm.Snapshots {
			n := sn.Name
			if sn.Current {
				n += "*"
			}
			names = append(names, n)
		}
		fmt.Printf("快照:       %s\n", strings.Join(names, ", "))
	}
	if rt != "" {
		fmt.Println("运行时:    " + rt)
	}
	if vm.LastError != "" {
		fmt.Println("最近错误:  " + vm.LastError)
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdPCI(c *agentclient.Client, args []string) error {
	if len(args) != 1 || args[0] != "list" {
		return fmt.Errorf("用法: virtagent pci list")
	}
	var info model.PCIInfo
	if err := c.DoJSON(http.MethodGet, "/pci", nil, &info); err != nil {
		return err
	}
	if g.jsonOut {
		printJSON(info)
		return nil
	}
	fmt.Printf("IOMMU 已启用: %v · VFIO 设备可用: %v\n", info.IOMMUEnabled, info.VFIOAvailable)
	if len(info.Devices) == 0 {
		fmt.Println("暂无可直通的 PCI/PCIe 设备")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "ADDRESS\tCLASS\tVENDOR:DEVICE\tDRIVER\tIOMMU\tBOOT-VGA")
	for _, d := range info.Devices {
		group := "-"
		if d.IOMMUGroup > 0 {
			group = strconv.Itoa(d.IOMMUGroup)
		}
		vendor := orDash(d.VendorName)
		fmt.Fprintf(w, "%s\t%s\t%s (%s:%s)\t%s\t%s\t%v\n", d.Address, d.ClassName, vendor, d.VendorID, d.DeviceID, orDash(d.Driver), group, d.BootVGA)
	}
	return w.Flush()
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func parseBoolLoose(v string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on", "y":
		return true, nil
	case "0", "false", "no", "off", "n":
		return false, nil
	}
	return false, fmt.Errorf("无效布尔值 %q", v)
}

// parseDiskSpec parses either a bare size ("10G") or a comma-separated
// key=value spec (size=10G,bus=scsi,cache=writeback,format=qcow2,io=native,
// discard=unmap,readonly=true,image=ID).
func parseDiskSpec(raw string) (model.VMDisk, error) {
	d := model.VMDisk{}
	parts := strings.Split(raw, ",")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		var k, v string
		if strings.Contains(part, "=") {
			kv := strings.SplitN(part, "=", 2)
			k, v = strings.ToLower(strings.TrimSpace(kv[0])), strings.TrimSpace(kv[1])
		} else if i == 0 {
			k, v = "size", part
		} else {
			return d, fmt.Errorf("磁盘参数 %q 无效（应使用 key=value）", part)
		}
		switch k {
		case "size":
			g, err := util.ParseSizeGiB(v)
			if err != nil {
				return d, fmt.Errorf("无效磁盘容量 %q: %w", v, err)
			}
			d.SizeGiB = g
		case "format":
			d.Format = strings.ToLower(v)
		case "bus":
			d.Bus = strings.ToLower(v)
		case "cache":
			d.Cache = strings.ToLower(v)
		case "io":
			d.IO = strings.ToLower(v)
		case "discard":
			d.Discard = strings.ToLower(v)
		case "readonly", "ro":
			b, err := parseBoolLoose(v)
			if err != nil {
				return d, err
			}
			d.Readonly = b
		case "image":
			d.ImageID = v
		default:
			return d, fmt.Errorf("未知磁盘参数 %q", k)
		}
	}
	if d.SizeGiB <= 0 {
		return d, fmt.Errorf("磁盘参数必须包含容量（如 10G 或 size=10G）")
	}
	return d, nil
}

// parseNICSpec parses "va-br0" or "network=va-br0,model=e1000,mac=52:54:00:11:22:33".
func parseNICSpec(raw string) (model.VMNIC, error) {
	n := model.VMNIC{}
	parts := strings.Split(raw, ",")
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "=") {
			if i == 0 && n.Network == "" {
				n.Network = part
				continue
			}
			return n, fmt.Errorf("网卡参数 %q 无效（应使用 key=value）", part)
		}
		kv := strings.SplitN(part, "=", 2)
		k, v := strings.ToLower(strings.TrimSpace(kv[0])), strings.TrimSpace(kv[1])
		switch k {
		case "network", "bridge", "net":
			n.Network = v
		case "model":
			n.Model = strings.ToLower(v)
		case "mac":
			n.MAC = strings.ToLower(v)
		default:
			return n, fmt.Errorf("未知网卡参数 %q", k)
		}
	}
	return n, nil
}

func parseUSBDevice(raw string) (model.USBDevice, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return model.USBDevice{}, fmt.Errorf("USB 设备 %q 格式无效（示例 046d:c52b）", raw)
	}
	return model.USBDevice{VendorID: strings.TrimPrefix(strings.ToLower(parts[0]), "0x"), ProductID: strings.TrimPrefix(strings.ToLower(parts[1]), "0x")}, nil
}

func cmdVMCreate(c *agentclient.Client, args []string) error {
	fs := newFlagSet("vm create")
	name := fs.String("name", "", "虚拟机名称 (必填)")
	desc := fs.String("desc", "", "描述")
	vcpus := fs.Int("vcpus", 1, "vCPU 数量")
	memory := fs.Int("memory", 512, "内存 MiB")
	maxMemory := fs.Int("max-memory", 0, "最大内存 MiB（0 表示与内存相同）")
	disk := fs.String("disk", "5G", "磁盘容量，如 5G / 512M")
	image := fs.String("image", "", "基础镜像 ID 或名称")
	iso := fs.String("iso", "", "首次启动挂载的 ISO 路径（位于 /data 下）")
	network := fs.String("network", "", "桥接网络名称")
	pci := fs.String("pci", "", "PCIe 直通设备地址，逗号分隔（如 0000:01:00.0,0000:02:00.0）")
	firmware := fs.String("firmware", "bios", "固件类型 bios|uefi")
	cpuMode := fs.String("cpu-mode", "", "CPU 模式 host-passthrough|host-model|maximum|custom")
	cpuModel := fs.String("cpu-model", "", "CPU 型号（custom 模式必填）")
	cpuSockets := fs.Int("cpu-sockets", 0, "CPU 插槽数")
	cpuCores := fs.Int("cpu-cores", 0, "每插槽核心数")
	cpuThreads := fs.Int("cpu-threads", 0, "每核心线程数")
	var diskSpecs multiFlag
	fs.Var(&diskSpecs, "disk-spec", "磁盘规格（可重复）：10G 或 size=10G,bus=scsi,cache=writeback,format=qcow2,io=native,discard=unmap,image=ID")
	var nicSpecs multiFlag
	fs.Var(&nicSpecs, "nic", "网卡规格（可重复）：network=va-br0,model=virtio,mac=...")
	bootOrder := fs.String("boot-order", "", "引导顺序，逗号分隔：hd,cdrom,network,fd")
	bootMenu := fs.Bool("boot-menu", false, "启用启动菜单（F12）")
	autostart := fs.Bool("autostart", false, "宿主机/服务启动时自动开机")
	vncListen := fs.String("vnc-listen", "", "VNC 监听地址（默认 127.0.0.1）")
	vncPort := fs.Int("vnc-port", 0, "VNC 固定端口 5900-65535（0 自动分配）")
	vncPassword := fs.String("vnc-password", "", "VNC 密码（最多 8 字符）")
	videoModel := fs.String("video-model", "", "显卡型号 virtio|qxl|vga|cirrus|bochs|none")
	videoMemory := fs.Int("video-memory", 0, "显存 KiB（0 默认）")
	videoHeads := fs.Int("video-heads", 0, "显示器数量（默认 1）")
	usb := fs.Bool("usb", false, "启用 USB 控制器 (qemu-xhci)")
	tablet := fs.Bool("tablet", false, "启用 USB tablet 输入设备")
	var usbDevices multiFlag
	fs.Var(&usbDevices, "usb-device", "USB 透传设备 vendor:product（可重复，如 046d:c52b）")
	cloudInit := fs.Bool("cloud-init", false, "启用 cloud-init NoCloud seed ISO")
	ciHostname := fs.String("cloud-init-hostname", "", "cloud-init 主机名")
	ciUser := fs.String("cloud-init-user", "root", "cloud-init 用户名")
	ciPassword := fs.String("cloud-init-password", "", "cloud-init 用户密码")
	var ciKeys multiFlag
	fs.Var(&ciKeys, "cloud-init-ssh-key", "cloud-init SSH 公钥（可重复）")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if *name == "" {
		return fmt.Errorf("必须通过 --name 指定虚拟机名称")
	}
	diskGiB, err := util.ParseSizeGiB(*disk)
	if err != nil {
		return fmt.Errorf("无效磁盘容量 %q: %w", *disk, err)
	}
	pciDevices := []string{}
	for _, part := range strings.Split(*pci, ",") {
		if s := strings.TrimSpace(part); s != "" {
			pciDevices = append(pciDevices, s)
		}
	}
	req := model.CreateVMRequest{
		Name: *name, Description: *desc, VCPUs: *vcpus, MemoryMiB: *memory, MaxMemoryMiB: *maxMemory,
		DiskSizeGiB: diskGiB, ImageID: *image, ISOPath: *iso, Network: *network,
		PCIDevices: pciDevices, Firmware: *firmware, CPUModel: *cpuModel, CPUMode: *cpuMode,
		CPUSockets: *cpuSockets, CPUCores: *cpuCores, CPUThreads: *cpuThreads,
		BootMenu: *bootMenu, AutoStart: *autostart, VNCListen: *vncListen, VNCStaticPort: *vncPort,
		VNCPassword: *vncPassword, VideoModel: *videoModel, VideoMemoryKB: *videoMemory, VideoHeads: *videoHeads,
		USBEnabled: *usb, InputTablet: *tablet,
	}
	if *bootOrder != "" {
		for _, p := range strings.Split(*bootOrder, ",") {
			if s := strings.TrimSpace(p); s != "" {
				req.BootOrder = append(req.BootOrder, s)
			}
		}
	}
	for _, raw := range diskSpecs {
		d, derr := parseDiskSpec(raw)
		if derr != nil {
			return derr
		}
		req.Disks = append(req.Disks, d)
	}
	if len(req.Disks) > 0 {
		// Legacy --disk/--image defaults should not interfere with explicit specs.
		req.DiskSizeGiB = 0
		req.ImageID = ""
	}
	for _, raw := range nicSpecs {
		n, nerr := parseNICSpec(raw)
		if nerr != nil {
			return nerr
		}
		req.NICs = append(req.NICs, n)
	}
	for _, raw := range usbDevices {
		dev, uerr := parseUSBDevice(raw)
		if uerr != nil {
			return uerr
		}
		req.USBDevices = append(req.USBDevices, dev)
	}
	if *cloudInit || *ciPassword != "" || len(ciKeys) > 0 || *ciHostname != "" {
		req.CloudInit = &model.CloudInitConfig{
			Enabled: true, Hostname: *ciHostname, Username: *ciUser, Password: *ciPassword, SSHKeys: append([]string(nil), ciKeys...),
		}
	}
	var accepted struct {
		TaskID string     `json:"taskId"`
		Task   model.Task `json:"task"`
	}
	if err := c.DoJSON(http.MethodPost, "/vms", req, &accepted); err != nil {
		return err
	}
	task, err := waitTask(c, accepted.TaskID)
	if err != nil {
		return err
	}
	var vm model.VM
	if len(task.Result) > 0 {
		if err := json.Unmarshal(task.Result, &vm); err != nil {
			return err
		}
	}
	if g.jsonOut {
		if vm.ID != "" {
			printJSON(vm)
		} else {
			printJSON(task)
		}
		return nil
	}
	fmt.Printf("虚拟机创建成功: %s (%s)\n", vm.Name, vm.ID)
	printVMDetail(vm)
	return nil
}

func fetchVM(c *agentclient.Client, idOrName string) (*model.VM, error) {
	var vm model.VM
	if err := c.DoJSON(http.MethodGet, "/vms/"+url.PathEscape(idOrName), nil, &vm); err != nil {
		return nil, err
	}
	return &vm, nil
}

func cmdVMUpdate(c *agentclient.Client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("用法: virtagent vm update <名称|ID> [选项]")
	}
	idOrName := args[0]
	rest := args[1:]
	fs := newFlagSet("vm update")
	desc := fs.String("desc", "", "描述")
	vcpus := fs.Int("vcpus", 0, "vCPU 数量")
	memory := fs.Int("memory", 0, "当前内存 MiB（运行中通过 balloon 在线调整）")
	maxMemory := fs.Int("max-memory", 0, "最大内存 MiB")
	iso := fs.String("iso", "", "ISO 镜像路径（空字符串表示移除）")
	firmware := fs.String("firmware", "", "固件类型 bios|uefi")
	cpuMode := fs.String("cpu-mode", "", "CPU 模式 host-passthrough|host-model|maximum|custom")
	cpuModel := fs.String("cpu-model", "", "CPU 型号")
	cpuSockets := fs.Int("cpu-sockets", 0, "CPU 插槽数")
	cpuCores := fs.Int("cpu-cores", 0, "每插槽核心数")
	cpuThreads := fs.Int("cpu-threads", 0, "每核心线程数")
	bootOrder := fs.String("boot-order", "", "引导顺序，逗号分隔（空字符串表示恢复默认）")
	bootMenu := fs.Bool("boot-menu", false, "启用启动菜单")
	autostart := fs.Bool("autostart", false, "自动开机")
	vncListen := fs.String("vnc-listen", "", "VNC 监听地址")
	vncPort := fs.Int("vnc-port", 0, "VNC 固定端口")
	vncPassword := fs.String("vnc-password", "", "VNC 密码")
	clearVNCPassword := fs.Bool("clear-vnc-password", false, "清除 VNC 密码")
	videoModel := fs.String("video-model", "", "显卡型号")
	videoMemory := fs.Int("video-memory", 0, "显存 KiB")
	videoHeads := fs.Int("video-heads", 0, "显示器数量")
	usb := fs.Bool("usb", false, "启用 USB 控制器")
	tablet := fs.Bool("tablet", false, "启用 USB tablet")
	var usbDevices multiFlag
	fs.Var(&usbDevices, "usb-device", "USB 透传设备 vendor:product（可重复）")
	var resizeDisks multiFlag
	fs.Var(&resizeDisks, "resize-disk", "磁盘扩容 INDEX=SIZE（如 0=10G）")
	var addDisks multiFlag
	fs.Var(&addDisks, "add-disk-spec", "新增磁盘规格（可重复）")
	var removeDisks multiFlag
	fs.Var(&removeDisks, "remove-disk", "移除磁盘 INDEX（可重复）")
	var nicSpecs multiFlag
	fs.Var(&nicSpecs, "nic", "替换网卡列表（可重复）")
	cloudInit := fs.Bool("cloud-init", false, "启用 cloud-init")
	clearCloudInit := fs.Bool("cloud-init-disable", false, "禁用 cloud-init")
	ciHostname := fs.String("cloud-init-hostname", "", "cloud-init 主机名")
	ciUser := fs.String("cloud-init-user", "", "cloud-init 用户名")
	ciPassword := fs.String("cloud-init-password", "", "cloud-init 密码")
	clearCIPassword := fs.Bool("clear-cloud-init-password", false, "清除 cloud-init 密码")
	var ciKeys multiFlag
	fs.Var(&ciKeys, "cloud-init-ssh-key", "cloud-init SSH 公钥（可重复）")
	if err := parseFlags(fs, rest); err != nil {
		return err
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	req := model.UpdateVMRequest{}
	if visited["desc"] {
		req.Description = desc
	}
	if visited["vcpus"] {
		req.VCPUs = vcpus
	}
	if visited["memory"] {
		req.MemoryMiB = memory
	}
	if visited["max-memory"] {
		req.MaxMemoryMiB = maxMemory
	}
	if visited["iso"] {
		req.ISOPath = iso
	}
	if visited["firmware"] {
		req.Firmware = firmware
	}
	if visited["cpu-mode"] {
		req.CPUMode = cpuMode
	}
	if visited["cpu-model"] {
		req.CPUModel = cpuModel
	}
	if visited["cpu-sockets"] {
		req.CPUSockets = cpuSockets
	}
	if visited["cpu-cores"] {
		req.CPUCores = cpuCores
	}
	if visited["cpu-threads"] {
		req.CPUThreads = cpuThreads
	}
	if visited["boot-order"] {
		order := []string{}
		for _, p := range strings.Split(*bootOrder, ",") {
			if s := strings.TrimSpace(p); s != "" {
				order = append(order, s)
			}
		}
		req.BootOrder = &order
	}
	if visited["boot-menu"] {
		req.BootMenu = bootMenu
	}
	if visited["autostart"] {
		req.AutoStart = autostart
	}
	if visited["vnc-listen"] {
		req.VNCListen = vncListen
	}
	if visited["vnc-port"] {
		req.VNCStaticPort = vncPort
	}
	if visited["vnc-password"] {
		req.VNCPassword = vncPassword
	}
	if visited["clear-vnc-password"] {
		req.ClearVNCPassword = *clearVNCPassword
	}
	if visited["video-model"] {
		req.VideoModel = videoModel
	}
	if visited["video-memory"] {
		req.VideoMemoryKB = videoMemory
	}
	if visited["video-heads"] {
		req.VideoHeads = videoHeads
	}
	if visited["usb"] {
		req.USBEnabled = usb
	}
	if visited["tablet"] {
		req.InputTablet = tablet
	}
	if visited["usb-device"] {
		devs := []model.USBDevice{}
		for _, raw := range usbDevices {
			dev, err := parseUSBDevice(raw)
			if err != nil {
				return err
			}
			devs = append(devs, dev)
		}
		req.USBDevices = &devs
	}
	if visited["cloud-init"] || visited["cloud-init-disable"] || visited["cloud-init-hostname"] ||
		visited["cloud-init-user"] || visited["cloud-init-password"] || visited["cloud-init-ssh-key"] {
		cur, err := fetchVM(c, idOrName)
		if err != nil {
			return err
		}
		ci := model.CloudInitConfig{Enabled: *cloudInit && !*clearCloudInit}
		if cur.CloudInit != nil {
			ci.Enabled = cur.CloudInit.Enabled
			ci.Hostname = cur.CloudInit.Hostname
			ci.Username = cur.CloudInit.Username
			ci.SSHKeys = append([]string(nil), cur.CloudInit.SSHKeys...)
		}
		if visited["cloud-init"] {
			ci.Enabled = *cloudInit
		}
		if visited["cloud-init-disable"] && *clearCloudInit {
			ci.Enabled = false
		}
		if visited["cloud-init-hostname"] {
			ci.Hostname = *ciHostname
		}
		if visited["cloud-init-user"] {
			ci.Username = *ciUser
		}
		if visited["cloud-init-password"] {
			ci.Password = *ciPassword
		}
		if visited["cloud-init-ssh-key"] {
			ci.SSHKeys = append([]string(nil), ciKeys...)
		}
		req.CloudInit = &ci
	}
	if visited["clear-cloud-init-password"] {
		req.ClearCloudInitPassword = *clearCIPassword
	}
	if visited["resize-disk"] || visited["add-disk-spec"] || visited["remove-disk"] {
		cur, err := fetchVM(c, idOrName)
		if err != nil {
			return err
		}
		disks := append([]model.VMDisk(nil), cur.Disks...)
		if len(disks) == 0 && cur.DiskPath != "" {
			disks = []model.VMDisk{{Path: cur.DiskPath, SizeGiB: cur.DiskSizeGiB, Format: "qcow2", Bus: "virtio", Discard: "ignore", ImageID: cur.ImageID}}
		}
		for _, raw := range resizeDisks {
			parts := strings.SplitN(raw, "=", 2)
			if len(parts) != 2 {
				return fmt.Errorf("无效扩容参数 %q（示例 0=10G）", raw)
			}
			idx, err := strconv.Atoi(strings.TrimSpace(parts[0]))
			if err != nil || idx < 0 || idx >= len(disks) {
				return fmt.Errorf("磁盘索引无效: %s", parts[0])
			}
			g, err := util.ParseSizeGiB(parts[1])
			if err != nil {
				return err
			}
			disks[idx].SizeGiB = g
		}
		for _, raw := range addDisks {
			d, err := parseDiskSpec(raw)
			if err != nil {
				return err
			}
			disks = append(disks, d)
		}
		removeIdx := map[int]bool{}
		for _, raw := range removeDisks {
			idx, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || idx < 0 || idx >= len(disks) {
				return fmt.Errorf("磁盘索引无效: %s", raw)
			}
			removeIdx[idx] = true
		}
		if len(removeIdx) > 0 {
			kept := []model.VMDisk{}
			for i, d := range disks {
				if !removeIdx[i] {
					kept = append(kept, d)
				}
			}
			disks = kept
		}
		req.Disks = &disks
	}
	if visited["nic"] {
		nics := []model.VMNIC{}
		for _, raw := range nicSpecs {
			n, err := parseNICSpec(raw)
			if err != nil {
				return err
			}
			nics = append(nics, n)
		}
		req.NICs = &nics
	}
	var vm model.VM
	if err := c.DoJSON(http.MethodPut, "/vms/"+url.PathEscape(idOrName), req, &vm); err != nil {
		return err
	}
	if g.jsonOut {
		printJSON(vm)
		return nil
	}
	fmt.Printf("虚拟机配置已更新: %s (%s)\n", vm.Name, vm.ID)
	printVMDetail(vm)
	return nil
}

func cmdVMClone(c *agentclient.Client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("用法: virtagent vm clone <源名称|ID> --name <新名称> [--desc 描述]")
	}
	source := args[0]
	fs := newFlagSet("vm clone")
	name := fs.String("name", "", "克隆后的新虚拟机名称 (必填)")
	desc := fs.String("desc", "", "克隆虚拟机描述（留空沿用源虚拟机描述）")
	if err := parseFlags(fs, args[1:]); err != nil {
		return err
	}
	if strings.TrimSpace(*name) == "" {
		return fmt.Errorf("必须通过 --name 指定新虚拟机名称")
	}
	var accepted struct {
		TaskID string     `json:"taskId"`
		Task   model.Task `json:"task"`
	}
	if err := c.DoJSON(http.MethodPost, "/vms/"+url.PathEscape(source)+"/clone",
		model.CloneVMRequest{Name: *name, Description: *desc}, &accepted); err != nil {
		return err
	}
	task, err := waitTask(c, accepted.TaskID)
	if err != nil {
		return err
	}
	var vm model.VM
	if len(task.Result) > 0 {
		if err := json.Unmarshal(task.Result, &vm); err != nil {
			return err
		}
	}
	if g.jsonOut {
		if vm.ID != "" {
			printJSON(vm)
		} else {
			printJSON(task)
		}
		return nil
	}
	fmt.Printf("虚拟机克隆成功: %s (%s)，源虚拟机 %s 已恢复运行状态\n", vm.Name, vm.ID, source)
	printVMDetail(vm)
	return nil
}

func cmdVMSnapshot(c *agentclient.Client, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("用法: virtagent vm snapshot list|create|revert|delete <名称|ID> ...")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm snapshot list <名称|ID>")
		}
		var resp struct {
			Snapshots []model.VMSnapshot `json:"snapshots"`
		}
		if err := c.DoJSON(http.MethodGet, "/vms/"+url.PathEscape(rest[0])+"/snapshots", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		if len(resp.Snapshots) == 0 {
			fmt.Println("暂无快照")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tCURRENT\tCREATED\tDESCRIPTION")
		for _, sn := range resp.Snapshots {
			fmt.Fprintf(w, "%s\t%v\t%s\t%s\n", sn.Name, sn.Current, sn.CreatedAt.Format("2006-01-02 15:04:05"), orDash(sn.Description))
		}
		return w.Flush()
	case "create":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm snapshot create <名称|ID> --name NAME [--desc D]")
		}
		fs := newFlagSet("vm snapshot create")
		name := fs.String("name", "", "快照名称 (必填)")
		desc := fs.String("desc", "", "快照描述")
		if err := parseFlags(fs, rest[1:]); err != nil {
			return err
		}
		if *name == "" {
			return fmt.Errorf("必须通过 --name 指定快照名称")
		}
		var sn model.VMSnapshot
		if err := c.DoJSON(http.MethodPost, "/vms/"+url.PathEscape(rest[0])+"/snapshots", model.CreateSnapshotRequest{Name: *name, Description: *desc}, &sn); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(sn)
		} else {
			fmt.Printf("快照已创建: %s (%s)\n", sn.Name, sn.Description)
		}
		return nil
	case "revert", "restore":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm snapshot revert <名称|ID> --name NAME")
		}
		fs := newFlagSet("vm snapshot revert")
		name := fs.String("name", "", "快照名称 (必填)")
		if err := parseFlags(fs, rest[1:]); err != nil {
			return err
		}
		if *name == "" {
			return fmt.Errorf("必须通过 --name 指定快照名称")
		}
		var vm model.VM
		if err := c.DoJSON(http.MethodPost, "/vms/"+url.PathEscape(rest[0])+"/snapshots/"+url.PathEscape(*name)+"/revert", nil, &vm); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(vm)
		} else {
			fmt.Printf("虚拟机 %s 已恢复到快照 %s\n", vm.Name, *name)
		}
		return nil
	case "delete", "rm":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent vm snapshot delete <名称|ID> --name NAME")
		}
		fs := newFlagSet("vm snapshot delete")
		name := fs.String("name", "", "快照名称 (必填)")
		if err := parseFlags(fs, rest[1:]); err != nil {
			return err
		}
		if *name == "" {
			return fmt.Errorf("必须通过 --name 指定快照名称")
		}
		var vm model.VM
		if err := c.DoJSON(http.MethodDelete, "/vms/"+url.PathEscape(rest[0])+"/snapshots/"+url.PathEscape(*name), nil, &vm); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(vm)
		} else {
			fmt.Printf("已删除虚拟机 %s 的快照 %s\n", vm.Name, *name)
		}
		return nil
	default:
		return fmt.Errorf("未知 snapshot 子命令 %q", sub)
	}
}

func cmdVMScreenshot(c *agentclient.Client, args []string) error {
	out := ""
	var pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case (a == "-o" || a == "--output") && i+1 < len(args):
			i++
			out = args[i]
		case strings.HasPrefix(a, "-o="):
			out = strings.TrimPrefix(a, "-o=")
		case strings.HasPrefix(a, "--output="):
			out = strings.TrimPrefix(a, "--output=")
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) < 1 {
		return fmt.Errorf("用法: virtagent vm screenshot <名称|ID> [-o 文件.png]")
	}
	idOrName := pos[0]
	data, mime, err := c.GetBinary("/vms/" + url.PathEscape(idOrName) + "/screenshot")
	if err != nil {
		return err
	}
	dest := out
	if dest == "" {
		dest = idOrName + ".png"
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return err
	}
	if g.jsonOut {
		printJSON(map[string]any{"file": dest, "bytes": len(data), "mime": mime})
	} else {
		fmt.Printf("截图已保存: %s (%d 字节, %s)\n", dest, len(data), mime)
	}
	return nil
}

// ---------- images ----------

func cmdImage(c *agentclient.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少 image 子命令 (list/import/get/verify/delete)")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		var resp struct {
			Images []model.Image `json:"images"`
		}
		if err := c.DoJSON(http.MethodGet, "/images", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		if len(resp.Images) == 0 {
			fmt.Println("暂无镜像")
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tID\tSIZE\tVIRTUAL\tREFS\tVERIFY\tSHA256")
		for _, im := range resp.Images {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", im.Name, im.ID, util.HumanBytes(im.SizeBytes), util.HumanBytes(im.VirtualSizeBytes), len(im.References), orDash(im.VerificationState), im.SHA256)
		}
		return w.Flush()
	case "get":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent image get <ID|名称>")
		}
		var im model.Image
		if err := c.DoJSON(http.MethodGet, "/images/"+url.PathEscape(rest[0]), nil, &im); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(im)
		} else {
			printImageDetail(im)
		}
		return nil
	case "import":
		return cmdImageImport(c, rest)
	case "delete", "rm":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent image delete <ID|名称>")
		}
		var resp map[string]any
		if err := c.DoJSON(http.MethodDelete, "/images/"+url.PathEscape(rest[0]), nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
		} else {
			fmt.Printf("已删除镜像 %s\n", rest[0])
		}
		return nil
	case "verify":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent image verify <ID|名称>")
		}
		var res model.ImageVerifyResult
		if err := c.DoJSON(http.MethodPost, "/images/"+url.PathEscape(rest[0])+"/verify", nil, &res); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(res)
		} else if res.OK {
			fmt.Printf("镜像校验通过: %s (SHA-256 一致，qemu-img check 无错误)\n", res.ImageID)
		} else {
			fmt.Printf("镜像校验未通过: %s\n", res.ImageID)
			for _, d := range res.Details {
				fmt.Println(" -", d)
			}
		}
		if !res.OK {
			return fmt.Errorf("镜像完整性校验未通过")
		}
		return nil
	default:
		return fmt.Errorf("未知 image 子命令 %q", sub)
	}
}

func printImageDetail(im model.Image) {
	refs := []string{}
	for _, r := range im.References {
		refs = append(refs, r.VMName)
	}
	fmt.Printf("名称:       %s\nID:         %s\n格式:       %s\n路径:       %s\n实际大小:   %s\n虚拟大小:   %s\nSHA-256:    %s\n引用虚拟机: %s\n校验状态:   %s\n创建时间:   %s\n",
		im.Name, im.ID, im.Format, im.Path, util.HumanBytes(im.SizeBytes), util.HumanBytes(im.VirtualSizeBytes), im.SHA256, orDash(strings.Join(refs, ", ")), orDash(im.VerificationState), im.CreatedAt.Format("2006-01-02 15:04:05"))
}

func cmdImageImport(c *agentclient.Client, args []string) error {
	fs := newFlagSet("image import")
	name := fs.String("name", "", "镜像名称")
	desc := fs.String("desc", "", "描述")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("用法: virtagent image import <qcow2文件路径> [--name 名称] [--desc 描述]")
	}
	filePath := fs.Arg(0)
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("打开镜像文件失败: %w", err)
	}
	defer f.Close()
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		var werr error
		if *name != "" {
			werr = mw.WriteField("name", *name)
		}
		if werr == nil && *desc != "" {
			werr = mw.WriteField("description", *desc)
		}
		if werr == nil {
			var part io.Writer
			part, werr = mw.CreateFormFile("file", filepath.Base(filePath))
			if werr == nil {
				_, werr = io.Copy(part, f)
			}
		}
		if werr == nil {
			werr = mw.Close()
		}
		_ = pw.CloseWithError(werr)
	}()
	req, err := http.NewRequest(http.MethodPost, c.ServerURL()+"/api/v1/images/import", pr)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	data, err := c.DoRaw(req)
	if err != nil {
		return err
	}
	var accepted struct {
		TaskID string `json:"taskId"`
	}
	if err := json.Unmarshal(data, &accepted); err != nil {
		return err
	}
	task, err := waitTask(c, accepted.TaskID)
	if err != nil {
		return err
	}
	var im model.Image
	if len(task.Result) > 0 {
		if err := json.Unmarshal(task.Result, &im); err != nil {
			return err
		}
	}
	if g.jsonOut {
		if im.ID != "" {
			printJSON(im)
		} else {
			printJSON(task)
		}
		return nil
	}
	fmt.Printf("镜像导入成功: %s (%s)\n", im.Name, im.ID)
	printImageDetail(im)
	return nil
}

// ---------- network ----------

func cmdNetwork(c *agentclient.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少 network 子命令 (list/create/delete)")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls", "status":
		var st model.NetworkStatus
		if err := c.DoJSON(http.MethodGet, "/networks", nil, &st); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(st)
			return nil
		}
		fmt.Println("网桥:")
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tSTATE\tADDRESSES\tCIDR\tMEMBERS\tMANAGED")
		for _, b := range st.Bridges {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%v\n", b.Name, b.State, orDash(strings.Join(b.Addresses, ",")), orDash(b.CIDR), orDash(strings.Join(b.Members, ",")), b.Managed)
		}
		_ = w.Flush()
		fmt.Println("\n宿主机接口:")
		w = tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "NAME\tTYPE\tSTATE\tMASTER\tADDRESSES")
		for _, i := range st.Interfaces {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", i.Name, i.Type, i.State, orDash(i.Master), orDash(strings.Join(i.Addresses, ",")))
		}
		_ = w.Flush()
		if len(st.Checks) > 0 {
			fmt.Println("\n连通性检查:")
			for _, ch := range st.Checks {
				mark := "OK"
				if !ch.OK {
					mark = "FAIL"
				}
				fmt.Printf("  [%s] %s: %s\n", mark, ch.Name, ch.Message)
			}
		}
		return nil
	case "create":
		fs := newFlagSet("network create")
		name := fs.String("name", "", "网桥名称")
		cidr := fs.String("cidr", "", "网关 CIDR")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *name == "" || *cidr == "" {
			return fmt.Errorf("用法: virtagent network create --name <名称> --cidr <网关CIDR>")
		}
		var st model.NetworkStatus
		if err := c.DoJSON(http.MethodPost, "/networks", map[string]string{"name": *name, "cidr": *cidr}, &st); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(st)
		} else {
			fmt.Printf("网桥 %s 已就绪\n", *name)
		}
		return nil
	case "delete", "rm":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent network delete <名称>")
		}
		var resp map[string]any
		if err := c.DoJSON(http.MethodDelete, "/networks/"+url.PathEscape(rest[0]), nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
		} else {
			fmt.Printf("已删除网桥 %s\n", rest[0])
		}
		return nil
	default:
		return fmt.Errorf("未知 network 子命令 %q", sub)
	}
}

// ---------- tasks ----------

func cmdTask(c *agentclient.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少 task 子命令 (list/get/cancel)")
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "list", "ls":
		var resp struct {
			Tasks []model.Task `json:"tasks"`
		}
		if err := c.DoJSON(http.MethodGet, "/tasks?limit=100", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "ID\tTYPE\tSTATUS\tPROGRESS\tRESOURCE\tMESSAGE")
		for _, t := range resp.Tasks {
			msg := t.Message
			if t.Error != "" {
				msg = t.Error
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%d%%\t%s %s\t%s\n", t.ID, t.Type, t.Status, t.Progress, t.ResourceType, t.ResourceName, msg)
		}
		return w.Flush()
	case "get":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent task get <ID>")
		}
		var t model.Task
		if err := c.DoJSON(http.MethodGet, "/tasks/"+url.PathEscape(rest[0]), nil, &t); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(t)
			return nil
		}
		fmt.Printf("ID:       %s\n类型:     %s\n状态:     %s (%d%%)\n消息:     %s\n", t.ID, t.Type, t.Status, t.Progress, t.Message)
		if t.Error != "" {
			fmt.Printf("错误:     %s\n", t.Error)
		}
		if t.ResourceID != "" {
			fmt.Printf("资源:     %s %s (%s)\n", t.ResourceType, t.ResourceName, t.ResourceID)
		}
		fmt.Printf("创建时间: %s\n", t.CreatedAt.Format("2006-01-02 15:04:05"))
		if len(t.Steps) > 0 {
			fmt.Println("步骤:")
			for _, s := range t.Steps {
				fmt.Printf("  - [%s] %s %s\n", s.Status, s.Name, s.Message)
			}
		}
		if len(t.Result) > 0 {
			var v any
			if json.Unmarshal(t.Result, &v) == nil {
				b, _ := json.MarshalIndent(v, "  ", "  ")
				fmt.Printf("结果:\n  %s\n", string(b))
			}
		}
		return nil
	case "cancel":
		if len(rest) < 1 {
			return fmt.Errorf("用法: virtagent task cancel <ID>")
		}
		var resp map[string]any
		if err := c.DoJSON(http.MethodPost, "/tasks/"+url.PathEscape(rest[0])+"/cancel", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
		} else {
			fmt.Printf("已发送取消请求: %s\n", rest[0])
		}
		return nil
	default:
		return fmt.Errorf("未知 task 子命令 %q", sub)
	}
}

// ---------- system ----------

func cmdSystem(c *agentclient.Client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("缺少 system 子命令 (health/storage/events/audit)")
	}
	sub := args[0]
	switch sub {
	case "health", "status":
		var h model.Health
		if err := c.DoJSON(http.MethodGet, "/health", nil, &h); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(h)
			return nil
		}
		fmt.Printf("系统状态: %s\n产品/版本: %s %s (%s)\n主机: %s  加速: %s  libvirt: %s\n默认网桥: %s  数据目录: %s\n运行时长: %d 秒\n服务:\n",
			h.Status, h.Product, h.Version, h.Stage, h.Hostname, h.Accel, orDash(h.LibvirtVersion), h.Bridge, h.DataDir, h.UptimeSeconds)
		for _, s := range h.Services {
			mark := "OK"
			if !s.OK {
				mark = "FAIL"
			}
			fmt.Printf("  [%s] %s: %s\n", mark, s.Name, s.Message)
		}
		if h.Storage != nil {
			fmt.Printf("存储: %s 已用 %.1f%% (总 %s / 可用 %s)，镜像 %d 个 %s，磁盘 %s，虚拟机 %d 台(运行 %d)\n",
				h.Storage.Path, h.Storage.UsagePercent, util.HumanBytes(int64(h.Storage.TotalBytes)), util.HumanBytes(int64(h.Storage.AvailableBytes)),
				h.Storage.ImageCount, util.HumanBytes(h.Storage.ImagesBytes), util.HumanBytes(h.Storage.DisksBytes), h.Storage.VMCount, h.Storage.RunningVMCount)
		}
		return nil
	case "storage":
		var st model.StorageUsage
		if err := c.DoJSON(http.MethodGet, "/storage", nil, &st); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(st)
		} else {
			fmt.Printf("路径: %s\n总容量: %s\n已用: %s (%.1f%%)\n可用: %s\n镜像占用: %s (%d 个)\n磁盘占用: %s\n虚拟机: %d 台 (运行 %d)\n",
				st.Path, util.HumanBytes(int64(st.TotalBytes)), util.HumanBytes(int64(st.UsedBytes)), st.UsagePercent, util.HumanBytes(int64(st.AvailableBytes)), util.HumanBytes(st.ImagesBytes), st.ImageCount, util.HumanBytes(st.DisksBytes), st.VMCount, st.RunningVMCount)
		}
		return nil
	case "events":
		var resp struct {
			Events []model.Event `json:"events"`
		}
		if err := c.DoJSON(http.MethodGet, "/events?limit=50", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "TIME\tLEVEL\tTYPE\tMESSAGE")
		for _, ev := range resp.Events {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", ev.Time.Format("2006-01-02 15:04:05"), ev.Level, ev.Type, ev.Message)
		}
		return w.Flush()
	case "audit":
		var resp struct {
			Audit []model.AuditRecord `json:"audit"`
		}
		if err := c.DoJSON(http.MethodGet, "/audit?limit=50", nil, &resp); err != nil {
			return err
		}
		if g.jsonOut {
			printJSON(resp)
			return nil
		}
		w := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(w, "TIME\tACTOR\tACTION\tRESOURCE\tRESULT\tERROR")
		for _, a := range resp.Audit {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s %s\t%s\t%s\n", a.Time.Format("2006-01-02 15:04:05"), a.Actor, a.Action, a.Resource, a.ResourceID, a.Result, a.Error)
		}
		return w.Flush()
	default:
		return fmt.Errorf("未知 system 子命令 %q", sub)
	}
}
