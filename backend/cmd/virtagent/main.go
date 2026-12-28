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
  vm create --name N [--vcpus 1] [--memory 512] [--disk 5G] [--image ID] [--iso /data/x.iso] [--network va-br0] [--pci 0000:01:00.0,...] [--desc D]
  vm get <名称|ID>                查看虚拟机详情
  vm start|stop|force-stop|reboot|restart <名称|ID>
  vm eject-iso <名称|ID>          弹出虚拟机挂载的 ISO 镜像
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
		return fmt.Errorf("缺少 vm 子命令 (list/create/get/start/stop/force-stop/reboot/delete/console/screenshot/log)")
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

func cmdVMCreate(c *agentclient.Client, args []string) error {
	fs := newFlagSet("vm create")
	name := fs.String("name", "", "虚拟机名称 (必填)")
	desc := fs.String("desc", "", "描述")
	vcpus := fs.Int("vcpus", 1, "vCPU 数量")
	memory := fs.Int("memory", 512, "内存 MiB")
	disk := fs.String("disk", "5G", "磁盘容量，如 5G / 512M")
	image := fs.String("image", "", "基础镜像 ID 或名称")
	iso := fs.String("iso", "", "首次启动挂载的 ISO 路径（位于 /data 下）")
	network := fs.String("network", "", "桥接网络名称")
	pci := fs.String("pci", "", "PCIe 直通设备地址，逗号分隔（如 0000:01:00.0,0000:02:00.0）")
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
		Name: *name, Description: *desc, VCPUs: *vcpus, MemoryMiB: *memory,
		DiskSizeGiB: diskGiB, ImageID: *image, ISOPath: *iso, Network: *network,
		PCIDevices: pciDevices,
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
