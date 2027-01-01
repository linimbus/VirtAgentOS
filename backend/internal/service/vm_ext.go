package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
	"virtagentos/internal/vmhost"
)

var (
	vmMACRe          = regexp.MustCompile(`^[0-9a-f]{2}(:[0-9a-f]{2}){5}$`)
	vmCPUModelRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.+-]{0,63}$`)
	vmSnapshotNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
	vmUnixUserRe     = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)
	vmHostnameRe     = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)
)

func validDiskFormat(v string) bool { return v == "qcow2" || v == "raw" }
func validDiskBus(v string) bool {
	switch v {
	case "virtio", "scsi", "sata", "ide", "usb":
		return true
	}
	return false
}

func validDiskCache(v string) bool {
	switch v {
	case "", "default", "none", "writeback", "writethrough", "unsafe", "directsync":
		return true
	}
	return false
}

func validDiskIO(v string) bool {
	switch v {
	case "", "default", "threads", "native", "io_uring":
		return true
	}
	return false
}

func validDiskDiscard(v string) bool { return v == "" || v == "ignore" || v == "unmap" }

func validNICModel(v string) bool {
	switch v {
	case "virtio", "e1000", "e1000e", "vmxnet3", "rtl8139":
		return true
	}
	return false
}

func validFirmware(v string) bool { return v == "bios" || v == "uefi" }

func validCPUMode(v string) bool {
	switch v {
	case "", "host-passthrough", "host-model", "maximum", "custom":
		return true
	}
	return false
}

func validVideoModel(v string) bool {
	switch v {
	case "", "virtio", "qxl", "vga", "cirrus", "bochs", "none":
		return true
	}
	return false
}

func validBootDev(v string) bool {
	switch v {
	case "hd", "cdrom", "network", "fd":
		return true
	}
	return false
}

func tapNameForIDAndIndex(id string, idx int) string {
	if idx == 0 {
		return tapNameForID(id)
	}
	clean := strings.ReplaceAll(id, "-", "")
	if len(clean) > 7 {
		clean = clean[:7]
	}
	return fmt.Sprintf("tap%s%02x", clean, idx)
}

func (s *VMService) vncBackendSecretPath(id string) string {
	return filepath.Join(s.app.Cfg.SecretsDir(), "vnc-qemu-"+id)
}

func (s *VMService) cloudInitSecretPath(id string) string {
	return filepath.Join(s.app.Cfg.SecretsDir(), "cloudinit-"+id)
}

func (s *VMService) cloudInitDir(id string) string {
	return filepath.Join(s.app.Cfg.CloudInitDir(), id)
}

func (s *VMService) nvramPath(id string) string {
	return filepath.Join(s.app.Cfg.NVRAMDir(), id+"_VARS.fd")
}

func readSecret(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(b)
}

func writeSecret(path, value string) error {
	if value == "" {
		_ = os.Remove(path)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(value), 0o600)
}

func cloneCloudInit(c *model.VMCloudInit) *model.VMCloudInit {
	if c == nil {
		return nil
	}
	cp := *c
	cp.SSHKeys = append([]string(nil), c.SSHKeys...)
	return &cp
}

func sanitizeHostname(name string) string {
	var b strings.Builder
	lower := strings.ToLower(strings.TrimSpace(name))
	prevDash := false
	for _, r := range lower {
		ok := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-'
		if ok {
			b.WriteRune(r)
			prevDash = r == '-'
		} else if !prevDash {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 63 {
		out = strings.TrimRight(out[:63], "-")
	}
	if out == "" {
		out = "virtagent-vm"
	}
	return out
}

// normalizeVMConfig fills defaults for persisted VMs and keeps legacy single
// disk/NIC fields synchronized with the list representation.
func (s *VMService) normalizeVMConfig(vm *model.VM) {
	if vm.VCPUs <= 0 {
		vm.VCPUs = 1
	}
	if vm.MemoryMiB <= 0 {
		vm.MemoryMiB = 512
	}
	if vm.MaxMemoryMiB < vm.MemoryMiB {
		vm.MaxMemoryMiB = vm.MemoryMiB
	}
	vm.Firmware = strings.ToLower(strings.TrimSpace(vm.Firmware))
	if vm.Firmware == "" {
		vm.Firmware = "bios"
	}
	vm.CPUMode = strings.ToLower(strings.TrimSpace(vm.CPUMode))
	vm.CPUModel = strings.TrimSpace(vm.CPUModel)
	if vm.VideoModel == "" {
		vm.VideoModel = "virtio"
	}
	if vm.VideoHeads <= 0 {
		vm.VideoHeads = 1
	}
	if vm.VNCListen == "" {
		vm.VNCListen = s.app.Cfg.VNCListen
	}
	if len(vm.Disks) == 0 && vm.DiskPath != "" {
		vm.Disks = []model.VMDisk{{
			Path: vm.DiskPath, SizeGiB: vm.DiskSizeGiB, Format: "qcow2", Bus: "virtio",
			Discard: "ignore", ImageID: vm.ImageID, TargetDev: "vda",
		}}
	}
	for i := range vm.Disks {
		d := &vm.Disks[i]
		if d.Format == "" {
			d.Format = "qcow2"
		}
		if d.Bus == "" {
			d.Bus = "virtio"
		}
		if d.Discard == "" {
			d.Discard = "ignore"
		}
		if d.Cache == "default" {
			d.Cache = ""
		}
		if d.IO == "default" {
			d.IO = ""
		}
	}
	targets := vmhost.DiskTargetDevs(vm.Disks)
	for i := range vm.Disks {
		if vm.Disks[i].TargetDev == "" {
			vm.Disks[i].TargetDev = targets[i]
		}
	}
	if len(vm.NICs) == 0 && vm.Network != "" {
		vm.NICs = []model.VMNIC{{Network: vm.Network, Model: "virtio", MAC: vm.MAC, TapName: vm.TapName}}
	}
	for i := range vm.NICs {
		n := &vm.NICs[i]
		if n.Model == "" {
			n.Model = "virtio"
		}
		if n.MAC == "" {
			n.MAC = util.RandomVMMAC()
		}
		if n.TapName == "" {
			n.TapName = tapNameForIDAndIndex(vm.ID, i)
		}
	}
	if len(vm.Disks) > 0 {
		vm.DiskPath = vm.Disks[0].Path
		vm.DiskSizeGiB = vm.Disks[0].SizeGiB
		vm.ImageID = vm.Disks[0].ImageID
	}
	if len(vm.NICs) > 0 {
		vm.Network = vm.NICs[0].Network
		vm.MAC = vm.NICs[0].MAC
		vm.TapName = vm.NICs[0].TapName
	}
	if vm.CloudInit != nil && vm.CloudInit.Username == "" {
		vm.CloudInit.Username = "root"
	}
	_, vncErr := os.Stat(s.vncBackendSecretPath(vm.ID))
	vm.VNCPasswordSet = vncErr == nil
	_, ciErr := os.Stat(s.cloudInitSecretPath(vm.ID))
	if vm.CloudInit != nil {
		vm.CloudInit.PasswordSet = ciErr == nil
	}
}

func validateCPUConfig(mode, cpuModel string, sockets, cores, threads, vcpus int) (string, string, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	cpuModel = strings.TrimSpace(cpuModel)
	if !validCPUMode(mode) {
		return "", "", fmt.Errorf("不支持的 CPU 模式 %q（可选 host-passthrough/host-model/maximum/custom）", mode)
	}
	if cpuModel != "" {
		if !vmCPUModelRe.MatchString(cpuModel) {
			return "", "", fmt.Errorf("CPU 型号 %q 不合法", cpuModel)
		}
		if mode == "" {
			mode = "custom"
		}
		if mode != "custom" && mode != "host-model" {
			return "", "", fmt.Errorf("CPU 模式 %s 不支持指定 CPU 型号", mode)
		}
	}
	if mode == "custom" && cpuModel == "" {
		return "", "", fmt.Errorf("custom CPU 模式必须指定 CPU 型号")
	}
	if sockets > 0 || cores > 0 || threads > 0 {
		if sockets <= 0 || cores <= 0 || threads <= 0 {
			return "", "", fmt.Errorf("CPU 拓扑必须同时填写 sockets/cores/threads")
		}
		if sockets > 128 || cores > 128 || threads > 128 {
			return "", "", fmt.Errorf("CPU 拓扑参数超出范围")
		}
		if sockets*cores*threads != vcpus {
			return "", "", fmt.Errorf("CPU 拓扑乘积 %d 必须等于 vCPU 数量 %d", sockets*cores*threads, vcpus)
		}
	}
	return mode, cpuModel, nil
}

func validateBootOrder(order []string) ([]string, error) {
	if len(order) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(order))
	seen := map[string]bool{}
	for _, raw := range order {
		dev := strings.ToLower(strings.TrimSpace(raw))
		if dev == "" {
			continue
		}
		if !validBootDev(dev) {
			return nil, fmt.Errorf("不支持的引导设备 %q（可选 hd/cdrom/network/fd）", raw)
		}
		if seen[dev] {
			continue
		}
		seen[dev] = true
		out = append(out, dev)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func validateVNCListen(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	bare := strings.TrimPrefix(strings.TrimSuffix(v, "]"), "[")
	if net.ParseIP(bare) != nil {
		return bare, nil
	}
	if strings.EqualFold(v, "localhost") {
		return "127.0.0.1", nil
	}
	return "", fmt.Errorf("VNC 监听地址 %q 不合法（需要 IP 地址）", v)
}

func validateVNCStaticPort(port int) error {
	if port == 0 {
		return nil
	}
	if port < 5900 || port > 65535 {
		return fmt.Errorf("VNC 端口必须在 5900-65535 之间（0 表示自动分配）")
	}
	return nil
}

func validateVNCPassword(pw string) error {
	if len(pw) > 8 {
		return fmt.Errorf("VNC 密码最多 8 个字符")
	}
	for _, r := range pw {
		if r < 32 || r > 126 {
			return fmt.Errorf("VNC 密码只能包含 ASCII 可见字符")
		}
	}
	return nil
}

func validateVideoConfig(modelName string, memoryKB, heads int) (string, int, int, error) {
	modelName = strings.ToLower(strings.TrimSpace(modelName))
	if modelName == "" {
		modelName = "virtio"
	}
	if !validVideoModel(modelName) {
		return "", 0, 0, fmt.Errorf("不支持的显卡型号 %q", modelName)
	}
	if memoryKB != 0 && (memoryKB < 4096 || memoryKB > 1048576) {
		return "", 0, 0, fmt.Errorf("显存大小必须在 4096-1048576 KiB 之间（0 表示默认）")
	}
	if heads == 0 {
		heads = 1
	}
	if heads < 1 || heads > 16 {
		return "", 0, 0, fmt.Errorf("显示器数量必须在 1-16 之间")
	}
	return modelName, memoryKB, heads, nil
}

func normalizeUSBDevices(in []model.USBDevice) ([]model.USBDevice, error) {
	if len(in) > 16 {
		return nil, fmt.Errorf("USB 透传设备最多 16 个")
	}
	out := make([]model.USBDevice, 0, len(in))
	seen := map[string]bool{}
	for _, d := range in {
		v := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d.VendorID)), "0x")
		p := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(d.ProductID)), "0x")
		if len(v) != 4 || len(p) != 4 {
			return nil, fmt.Errorf("USB 设备 %s:%s 格式无效（需 4 位十六进制 vendorId:productId）", d.VendorID, d.ProductID)
		}
		if _, err := hex.DecodeString(v + p); err != nil {
			return nil, fmt.Errorf("USB 设备 %s:%s 格式无效（需 4 位十六进制 vendorId:productId）", d.VendorID, d.ProductID)
		}
		key := v + ":" + p
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, model.USBDevice{VendorID: v, ProductID: p})
	}
	return out, nil
}

func normalizeCloudInitConfig(in *model.CloudInitConfig, vmName string) (*model.CloudInitConfig, error) {
	if in == nil {
		return nil, nil
	}
	out := &model.CloudInitConfig{
		Enabled:  in.Enabled,
		Hostname: strings.TrimSpace(in.Hostname),
		Username: strings.TrimSpace(in.Username),
		Password: in.Password,
	}
	if out.Username == "" {
		out.Username = "root"
	}
	if !vmUnixUserRe.MatchString(out.Username) {
		return nil, fmt.Errorf("cloud-init 用户名 %q 不合法（小写字母/数字/下划线/短横线）", out.Username)
	}
	if out.Hostname == "" {
		out.Hostname = sanitizeHostname(vmName)
	} else if !vmHostnameRe.MatchString(out.Hostname) {
		return nil, fmt.Errorf("cloud-init 主机名 %q 不合法（字母/数字/短横线，最长 63 字符）", out.Hostname)
	}
	if len(out.Password) > 128 || strings.ContainsAny(out.Password, "\r\n\x00") {
		return nil, fmt.Errorf("cloud-init 密码最长 128 字符且不能包含换行")
	}
	for _, raw := range in.SSHKeys {
		for _, line := range strings.Split(raw, "\n") {
			k := strings.TrimSpace(line)
			if k == "" {
				continue
			}
			if len(k) > 8192 || strings.ContainsAny(k, "\r\x00") {
				return nil, fmt.Errorf("SSH 公钥格式无效")
			}
			fields := strings.Fields(k)
			if len(fields) < 2 {
				return nil, fmt.Errorf("SSH 公钥格式无效（需要 \"类型 公钥\"）")
			}
			out.SSHKeys = append(out.SSHKeys, k)
		}
	}
	return out, nil
}

func yamlQuote(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 32 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// generateCloudInitSeed renders user-data/meta-data and builds a NoCloud CIDATA
// ISO. The password is supplied separately (read from the secret store).
func (s *VMService) generateCloudInitSeed(vm *model.VM, password string) error {
	if vm.CloudInit == nil || !vm.CloudInit.Enabled {
		if vm.CloudInit != nil {
			vm.CloudInit.SeedPath = ""
		}
		_ = os.RemoveAll(s.cloudInitDir(vm.ID))
		if vm.CloudInit == nil || !vm.CloudInit.Enabled {
			// Keep any unrelated files untouched; only remove the generated dir.
		}
		return nil
	}
	ci := vm.CloudInit
	hostname := ci.Hostname
	if hostname == "" {
		hostname = sanitizeHostname(vm.Name)
		ci.Hostname = hostname
	}
	username := ci.Username
	if username == "" {
		username = "root"
		ci.Username = username
	}
	dir := s.cloudInitDir(vm.ID)
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("创建 cloud-init 种子目录失败: %w", err)
	}
	var ud strings.Builder
	ud.WriteString("#cloud-config\n")
	fmt.Fprintf(&ud, "hostname: %s\n", yamlQuote(hostname))
	ud.WriteString("manage_etc_hosts: true\n")
	ud.WriteString("preserve_hostname: false\n")
	ud.WriteString("disable_root: false\n")
	ud.WriteString("ssh_pwauth: true\n")
	ud.WriteString("users:\n")
	fmt.Fprintf(&ud, "  - name: %s\n", yamlQuote(username))
	ud.WriteString("    gecos: \"VirtAgentOS\"\n")
	ud.WriteString("    shell: \"/bin/bash\"\n")
	ud.WriteString("    lock_passwd: false\n")
	if username != "root" {
		ud.WriteString("    sudo: \"ALL=(ALL) NOPASSWD:ALL\"\n")
	}
	if password != "" {
		fmt.Fprintf(&ud, "    plain_text_passwd: %s\n", yamlQuote(password))
	}
	if len(ci.SSHKeys) > 0 {
		ud.WriteString("    ssh_authorized_keys:\n")
		for _, k := range ci.SSHKeys {
			fmt.Fprintf(&ud, "      - %s\n", yamlQuote(k))
		}
	}
	if password != "" {
		// chpasswd ensures the password also works on images whose cloud-init
		// version ignores plain_text_passwd for pre-existing accounts.
		ud.WriteString("chpasswd:\n")
		ud.WriteString("  expire: false\n")
		ud.WriteString("  list: |\n")
		fmt.Fprintf(&ud, "    %s:%s\n", username, password)
	}
	udPath := filepath.Join(dir, "user-data")
	mdPath := filepath.Join(dir, "meta-data")
	if err := os.WriteFile(udPath, []byte(ud.String()), 0o600); err != nil {
		return fmt.Errorf("写入 cloud-init user-data 失败: %w", err)
	}
	md := fmt.Sprintf("instance-id: %s-%d\nlocal-hostname: %s\n", vm.ID, time.Now().UnixNano(), hostname)
	if err := os.WriteFile(mdPath, []byte(md), 0o600); err != nil {
		return fmt.Errorf("写入 cloud-init meta-data 失败: %w", err)
	}
	seedPath := filepath.Join(dir, "seed.iso")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.GenISOImage,
		"-quiet", "-output", seedPath, "-volid", "CIDATA", "-joliet", "-rock", "user-data", "meta-data")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	// Remove plaintext staging files; the generated ISO is what libvirt attaches.
	_ = os.Remove(udPath)
	_ = os.Remove(mdPath)
	if err != nil {
		return fmt.Errorf("生成 cloud-init seed ISO 失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	_ = os.Chmod(seedPath, 0o644)
	ci.SeedPath = seedPath
	return nil
}

// ovmfPaths locates a split OVMF code/vars pair suitable for libvirt pflash.
func (s *VMService) ovmfPaths() (code, vars string, err error) {
	type pair struct{ code, vars string }
	candidates := []pair{
		{"/usr/share/OVMF/OVMF_CODE_4M.fd", "/usr/share/OVMF/OVMF_VARS_4M.fd"},
		{"/usr/share/OVMF/OVMF_CODE.fd", "/usr/share/OVMF/OVMF_VARS.fd"},
		{"/usr/share/ovmf/OVMF_CODE.fd", "/usr/share/ovmf/OVMF_VARS.fd"},
		{"/usr/share/edk2/ovmf/OVMF_CODE.fd", "/usr/share/edk2/ovmf/OVMF_VARS.fd"},
	}
	for _, p := range candidates {
		if st, e := os.Stat(p.code); e == nil && !st.IsDir() {
			if vs, e2 := os.Stat(p.vars); e2 == nil && !vs.IsDir() {
				return p.code, p.vars, nil
			}
		}
	}
	return "", "", fmt.Errorf("UEFI 固件不可用（未找到 OVMF CODE/VARS 文件，请安装 ovmf）")
}

func (s *VMService) ensureNVRAM(id string, varsTemplate string) (string, error) {
	path := s.nvramPath(id)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	tmpl, err := os.ReadFile(varsTemplate)
	if err != nil {
		return "", fmt.Errorf("读取 OVMF VARS 模板失败: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, tmpl, 0o644); err != nil {
		return "", fmt.Errorf("写入 NVRAM 文件失败: %w", err)
	}
	return path, nil
}

func (s *VMService) qemuCreateDiskFmt(diskPath string, sizeGiB int, format, backing string) error {
	if format == "" {
		format = "qcow2"
	}
	args := []string{"create", "-f", format}
	if backing != "" {
		if format != "qcow2" {
			return fmt.Errorf("只有 qcow2 磁盘可以指定基础镜像")
		}
		args = append(args, "-F", "qcow2", "-b", backing)
	}
	args = append(args, diskPath, fmt.Sprintf("%dG", sizeGiB))
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.QemuImg, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("创建虚拟磁盘失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *VMService) qemuResizeDisk(diskPath string, sizeGiB int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.QemuImg, "resize", diskPath, fmt.Sprintf("%dG", sizeGiB))
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("调整虚拟磁盘容量失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *VMService) allocateDiskPath(id string, index int, format string) string {
	ext := ".qcow2"
	if format == "raw" {
		ext = ".raw"
	}
	if index == 0 {
		return filepath.Join(s.app.Cfg.DiskDir(), id+ext)
	}
	return filepath.Join(s.app.Cfg.DiskDir(), util.NewUUID()+ext)
}

func (s *VMService) validateDiskSpec(d *model.VMDisk, index int) error {
	if d.SizeGiB < 1 || d.SizeGiB > s.app.Cfg.MaxDiskSizeGiB {
		return fmt.Errorf("第 %d 块磁盘容量必须在 1 到 %d GiB 之间", index+1, s.app.Cfg.MaxDiskSizeGiB)
	}
	if d.Format == "" {
		d.Format = "qcow2"
	}
	if !validDiskFormat(d.Format) {
		return fmt.Errorf("第 %d 块磁盘格式 %q 不支持（可选 qcow2/raw）", index+1, d.Format)
	}
	if d.Bus == "" {
		d.Bus = "virtio"
	}
	if !validDiskBus(d.Bus) {
		return fmt.Errorf("第 %d 块磁盘总线 %q 不支持（可选 virtio/scsi/sata/ide/usb）", index+1, d.Bus)
	}
	if !validDiskCache(d.Cache) {
		return fmt.Errorf("第 %d 块磁盘缓存模式 %q 不支持", index+1, d.Cache)
	}
	if !validDiskIO(d.IO) {
		return fmt.Errorf("第 %d 块磁盘 IO 模式 %q 不支持", index+1, d.IO)
	}
	if !validDiskDiscard(d.Discard) {
		return fmt.Errorf("第 %d 块磁盘 discard 模式 %q 不支持", index+1, d.Discard)
	}
	if d.Cache == "default" {
		d.Cache = ""
	}
	if d.IO == "default" {
		d.IO = ""
	}
	if d.Discard == "" {
		d.Discard = "ignore"
	}
	return nil
}

func (s *VMService) validateNICSpec(n *model.VMNIC) error {
	if n.Network == "" {
		n.Network = s.app.Cfg.Bridge
	}
	if !s.app.Net.IsValidNetwork(n.Network) {
		return fmt.Errorf("网络 %q 不存在或非法，可用网桥: %s", n.Network, s.bridgeNames())
	}
	if n.Model == "" {
		n.Model = "virtio"
	}
	if !validNICModel(n.Model) {
		return fmt.Errorf("网卡型号 %q 不支持（可选 virtio/e1000/e1000e/vmxnet3/rtl8139）", n.Model)
	}
	if n.MAC != "" {
		m := strings.ToLower(strings.TrimSpace(n.MAC))
		if !vmMACRe.MatchString(m) {
			return fmt.Errorf("MAC 地址 %q 格式无效（示例 52:54:00:12:34:56）", n.MAC)
		}
		n.MAC = m
	}
	return nil
}

func (s *VMService) macInUseLocked(mac, exceptVMID string) string {
	for _, other := range s.vms {
		if other.ID == exceptVMID {
			continue
		}
		for i := range other.NICs {
			if strings.EqualFold(other.NICs[i].MAC, mac) {
				return other.Name
			}
		}
		if len(other.NICs) == 0 && strings.EqualFold(other.MAC, mac) {
			return other.Name
		}
	}
	return ""
}

func (s *VMService) generateUniqueMACLocked(vmID string, extra map[string]bool) string {
	for i := 0; i < 100; i++ {
		m := util.RandomVMMAC()
		if extra[m] {
			continue
		}
		if s.macInUseLocked(m, vmID) != "" {
			continue
		}
		return m
	}
	return util.RandomVMMAC()
}

func (s *VMService) staticPortInUseLocked(port int, exceptVMID string) string {
	if port == 0 {
		return ""
	}
	for _, other := range s.vms {
		if other.ID == exceptVMID {
			continue
		}
		if other.VNCStaticPort == port {
			return other.Name
		}
	}
	return ""
}

func (s *VMService) resolveDiskImage(d *model.VMDisk, index int) (*model.Image, error) {
	if d.ImageID == "" {
		return nil, nil
	}
	img, err := s.app.Images.Resolve(d.ImageID)
	if err != nil {
		return nil, fmt.Errorf("第 %d 块磁盘基础镜像无效: %w", index+1, err)
	}
	if d.Format == "" {
		d.Format = "qcow2"
	}
	if d.Format != "qcow2" {
		return nil, fmt.Errorf("第 %d 块磁盘使用基础镜像时格式必须为 qcow2", index+1)
	}
	requiredGiB := int((img.VirtualSizeBytes + (1 << 30) - 1) / (1 << 30))
	if d.SizeGiB < requiredGiB {
		return nil, fmt.Errorf("第 %d 块磁盘容量 %d GiB 小于基础镜像虚拟容量 %d GiB", index+1, d.SizeGiB, requiredGiB)
	}
	return img, nil
}

func (s *VMService) domainSpecFor(vm *model.VM, bootISO bool) vmhost.DomainSpec {
	spec := vmhost.DomainSpec{
		Name:           vm.Name,
		UUID:           vm.ID,
		VCPUs:          vm.VCPUs,
		MemoryMiB:      vm.MemoryMiB,
		MaxMemoryMiB:   vm.MaxMemoryMiB,
		DiskPath:       vm.DiskPath,
		TapName:        vm.TapName,
		MAC:            vm.MAC,
		Bridge:         vm.Network,
		SerialLog:      vm.SerialLog,
		ScriptPath:     filepath.Join(s.app.Cfg.ScriptsDir, "qemu-ifup"),
		DownScriptPath: filepath.Join(s.app.Cfg.ScriptsDir, "qemu-ifdown"),
		Accel:          s.app.accel(),
		VNCListen:      vm.VNCListen,
		ISOPath:        vm.ISOPath,
		BootISO:        bootISO && vm.ISOPath != "",
		PCIDevices:     append([]string(nil), vm.PCIDevices...),
		Disks:          append([]model.VMDisk(nil), vm.Disks...),
		NICs:           append([]model.VMNIC(nil), vm.NICs...),
		Firmware:       vm.Firmware,
		CPUMode:        vm.CPUMode,
		CPUModel:       vm.CPUModel,
		CPUSockets:     vm.CPUSockets,
		CPUCores:       vm.CPUCores,
		CPUThreads:     vm.CPUThreads,
		BootOrder:      append([]string(nil), vm.BootOrder...),
		BootMenu:       vm.BootMenu,
		VNCPort:        vm.VNCStaticPort,
		VNCPassword:    readSecret(s.vncBackendSecretPath(vm.ID)),
		VideoModel:     vm.VideoModel,
		VideoMemoryKB:  vm.VideoMemoryKB,
		VideoHeads:     vm.VideoHeads,
		USBEnabled:     vm.USBEnabled,
		InputTablet:    vm.InputTablet,
		USBDevices:     append([]model.USBDevice(nil), vm.USBDevices...),
	}
	if spec.VNCListen == "" {
		spec.VNCListen = s.app.Cfg.VNCListen
	}
	if vm.CloudInit != nil && vm.CloudInit.Enabled && vm.CloudInit.SeedPath != "" {
		spec.CloudInitISO = vm.CloudInit.SeedPath
	}
	if strings.EqualFold(vm.Firmware, "uefi") {
		if code, vars, err := s.ovmfPaths(); err == nil {
			spec.LoaderPath = code
			spec.NVRAMPath = s.nvramPath(vm.ID)
			spec.NVRAMTemplate = vars
		}
	}
	return spec
}

// ValidateCreateNICs validates and normalizes NICs for creation; caller must
// hold s.mu when checking cross-VM MAC uniqueness (the lock is only used here
// for MAC lookup and must be held by callers that need atomicity).
func (s *VMService) validateNICsForRequest(nics []model.VMNIC, vmID string, existing []model.VMNIC) ([]model.VMNIC, error) {
	if len(nics) == 0 {
		return nil, fmt.Errorf("至少需要配置一张网卡")
	}
	if len(nics) > 10 {
		return nil, fmt.Errorf("最多支持 10 张网卡")
	}
	out := make([]model.VMNIC, 0, len(nics))
	seenMAC := map[string]bool{}
	seenTap := map[string]bool{}
	for i := range nics {
		n := nics[i]
		if err := s.validateNICSpec(&n); err != nil {
			return nil, err
		}
		if n.MAC == "" {
			// Preserve an existing interface when possible; the UI sends the
			// existing MAC, so an empty MAC means a newly added NIC.
			n.MAC = s.generateUniqueMACLocked(vmID, seenMAC)
		} else {
			if seenMAC[n.MAC] {
				return nil, fmt.Errorf("网卡 MAC 地址 %s 重复", n.MAC)
			}
			if owner := s.macInUseLocked(n.MAC, vmID); owner != "" {
				return nil, fmt.Errorf("MAC 地址 %s 已被虚拟机 %q 使用", n.MAC, owner)
			}
		}
		seenMAC[n.MAC] = true
		// Reuse the existing tap when the MAC matches a previous NIC.
		tap := ""
		for _, old := range existing {
			if strings.EqualFold(old.MAC, n.MAC) && old.TapName != "" {
				tap = old.TapName
				break
			}
		}
		if tap == "" {
			tap = tapNameForIDAndIndex(vmID, i)
			for j := 0; seenTap[tap]; j++ {
				tap = tapNameForIDAndIndex(vmID, len(nics)+j)
			}
		}
		if seenTap[tap] {
			return nil, fmt.Errorf("网卡 tap 名称冲突: %s", tap)
		}
		seenTap[tap] = true
		n.TapName = tap
		out = append(out, n)
	}
	return out, nil
}

// ---------------- update ----------------

func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameUSBDevices(a, b []model.USBDevice) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func sameNICs(a, b []model.VMNIC) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Network != b[i].Network || a[i].Model != b[i].Model ||
			!strings.EqualFold(a[i].MAC, b[i].MAC) || a[i].TapName != b[i].TapName {
			return false
		}
	}
	return true
}

// Update applies a partial configuration update. Running VMs support live
// memory balloon changes and disk expansion; structural changes require the VM
// to be stopped.
func (s *VMService) Update(idOrName string, req model.UpdateVMRequest) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	next := cloneVM(old)
	next.Runtime = nil
	// Ensure legacy fields/lists are normalized for diffing.
	s.normalizeVMConfig(next)
	s.normalizeVMConfig(old)

	info, ierr := s.app.LV.Info(old.Name)
	if ierr != nil && !vmhost.NotFound(ierr) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", ierr)
	}
	domainExists := ierr == nil
	active := domainExists && info != nil && info.Active

	var cleanupFiles []string
	var removeFiles []string
	var addedTaps []string
	var removedTaps []string
	var newSecrets []string
	var clearSecrets []string
	var vncSecretTouched bool
	var vncSecretOld string
	var cloudSecretTouched bool
	var cloudSecretOld string
	var cleanupNVRAM string
	xmlDirty := false
	committed := false
	cleanup := func() {
		for _, f := range cleanupFiles {
			_ = os.Remove(f)
		}
		for _, t := range addedTaps {
			s.app.Net.RemoveTapMapping(t)
		}
		for _, f := range newSecrets {
			_ = os.Remove(f)
		}
		if vncSecretTouched {
			_ = writeSecret(s.vncBackendSecretPath(next.ID), vncSecretOld)
		}
		if cloudSecretTouched {
			_ = writeSecret(s.cloudInitSecretPath(next.ID), cloudSecretOld)
		}
		if cleanupNVRAM != "" {
			_ = os.Remove(cleanupNVRAM)
		}
	}
	defer func() {
		if !committed {
			cleanup()
		}
	}()
	rollbackSecret := func(path, oldVal string) { _ = writeSecret(path, oldVal) }

	requiresStop := func(what string) error {
		if active {
			return fmt.Errorf("虚拟机正在运行，%s 需要先关机后再修改", what)
		}
		return nil
	}

	if req.Description != nil {
		next.Description = strings.TrimSpace(*req.Description)
	}
	if req.AutoStart != nil {
		next.AutoStart = *req.AutoStart
	}
	if req.BootMenu != nil && *req.BootMenu != old.BootMenu {
		next.BootMenu = *req.BootMenu
		xmlDirty = true
	}
	if req.BootOrder != nil {
		order, err := validateBootOrder(*req.BootOrder)
		if err != nil {
			return nil, err
		}
		if !sameStringSlice(order, old.BootOrder) {
			next.BootOrder = order
			xmlDirty = true
		}
	}

	if req.ISOPath != nil {
		isoPath := ""
		if strings.TrimSpace(*req.ISOPath) != "" {
			isoPath, err = s.app.Files.ResolveISO(*req.ISOPath)
			if err != nil {
				return nil, fmt.Errorf("ISO 镜像无效: %w", err)
			}
		}
		if isoPath != old.ISOPath {
			if err := requiresStop("修改 ISO 镜像"); err != nil {
				return nil, err
			}
			next.ISOPath = isoPath
			next.ISOFirstBoot = isoPath != ""
			xmlDirty = true
		}
	}

	if req.PCIDevices != nil {
		normalized, err := s.app.PCI.Validate(*req.PCIDevices)
		if err != nil {
			return nil, err
		}
		if len(normalized) != len(old.PCIDevices) || !sameStringSlice(normalized, old.PCIDevices) {
			if err := requiresStop("修改 PCIe 直通设备"); err != nil {
				return nil, err
			}
			for _, wanted := range normalized {
				for _, other := range s.vms {
					if other.ID == next.ID {
						continue
					}
					for _, used := range other.PCIDevices {
						if used == wanted {
							return nil, fmt.Errorf("PCI 设备 %s 已被虚拟机 %q 绑定，不能重复分配", wanted, other.Name)
						}
					}
				}
			}
			next.PCIDevices = normalized
			xmlDirty = true
		}
	}

	// ---- scalar CPU/memory/firmware/display/USB ----
	newMaxMem := next.MaxMemoryMiB
	if req.MaxMemoryMiB != nil {
		newMaxMem = *req.MaxMemoryMiB
	}
	newMem := next.MemoryMiB
	if req.MemoryMiB != nil {
		newMem = *req.MemoryMiB
	}
	memChanged := newMem != old.MemoryMiB
	maxMemChanged := newMaxMem != old.MaxMemoryMiB
	if maxMemChanged {
		if err := requiresStop("修改最大内存"); err != nil {
			return nil, err
		}
	}
	if memChanged && active {
		// Live balloon adjustment is only valid within the existing maximum.
		if newMem < 128 || newMem > old.MaxMemoryMiB {
			return nil, fmt.Errorf("运行中调整内存必须在 128 到 %d MiB 之间（最大内存变更需关机）", old.MaxMemoryMiB)
		}
	}
	if newMem < 128 || newMem > s.app.Cfg.MaxMemoryMiB {
		return nil, fmt.Errorf("内存大小必须在 128 到 %d MiB 之间", s.app.Cfg.MaxMemoryMiB)
	}
	if newMaxMem < newMem {
		return nil, fmt.Errorf("最大内存不能小于当前内存")
	}
	if newMaxMem > s.app.Cfg.MaxMemoryMiB {
		return nil, fmt.Errorf("最大内存不能超过 %d MiB", s.app.Cfg.MaxMemoryMiB)
	}
	next.MemoryMiB = newMem
	next.MaxMemoryMiB = newMaxMem
	if memChanged || maxMemChanged {
		xmlDirty = true
	}

	newVCPUs := next.VCPUs
	if req.VCPUs != nil {
		newVCPUs = *req.VCPUs
	}
	newSockets, newCores, newThreads := next.CPUSockets, next.CPUCores, next.CPUThreads
	if req.CPUSockets != nil {
		newSockets = *req.CPUSockets
	}
	if req.CPUCores != nil {
		newCores = *req.CPUCores
	}
	if req.CPUThreads != nil {
		newThreads = *req.CPUThreads
	}
	newCPUMode, newCPUModel := next.CPUMode, next.CPUModel
	if req.CPUMode != nil {
		newCPUMode = *req.CPUMode
	}
	if req.CPUModel != nil {
		newCPUModel = *req.CPUModel
	}
	if newVCPUs < 1 || newVCPUs > s.app.Cfg.MaxVCPUs {
		return nil, fmt.Errorf("vCPU 数量必须在 1 到 %d 之间", s.app.Cfg.MaxVCPUs)
	}
	cpuMode, cpuModel, err := validateCPUConfig(newCPUMode, newCPUModel, newSockets, newCores, newThreads, newVCPUs)
	if err != nil {
		return nil, err
	}
	if newVCPUs != old.VCPUs || cpuMode != old.CPUMode || cpuModel != old.CPUModel ||
		newSockets != old.CPUSockets || newCores != old.CPUCores || newThreads != old.CPUThreads {
		if err := requiresStop("修改 CPU 配置"); err != nil {
			return nil, err
		}
		xmlDirty = true
	}
	next.VCPUs, next.CPUMode, next.CPUModel = newVCPUs, cpuMode, cpuModel
	next.CPUSockets, next.CPUCores, next.CPUThreads = newSockets, newCores, newThreads

	newFirmware := next.Firmware
	if req.Firmware != nil {
		newFirmware = strings.ToLower(strings.TrimSpace(*req.Firmware))
	}
	if newFirmware == "" {
		newFirmware = "bios"
	}
	if !validFirmware(newFirmware) {
		return nil, fmt.Errorf("不支持的固件类型 %q（可选 bios/uefi）", newFirmware)
	}
	if newFirmware != old.Firmware {
		if err := requiresStop("修改固件类型"); err != nil {
			return nil, err
		}
		if newFirmware == "uefi" {
			if _, _, err := s.ovmfPaths(); err != nil {
				return nil, err
			}
		}
		xmlDirty = true
	}
	next.Firmware = newFirmware

	newVNCListen := next.VNCListen
	if req.VNCListen != nil {
		newVNCListen = *req.VNCListen
	}
	vncListen, err := validateVNCListen(newVNCListen)
	if err != nil {
		return nil, err
	}
	if vncListen == "" {
		vncListen = s.app.Cfg.VNCListen
	}
	newVNCPort := next.VNCStaticPort
	if req.VNCStaticPort != nil {
		newVNCPort = *req.VNCStaticPort
	}
	if err := validateVNCStaticPort(newVNCPort); err != nil {
		return nil, err
	}
	if owner := s.staticPortInUseLocked(newVNCPort, next.ID); owner != "" {
		return nil, fmt.Errorf("VNC 端口 %d 已被虚拟机 %q 使用", newVNCPort, owner)
	}
	pwChanged := false
	newPw := readSecret(s.vncBackendSecretPath(next.ID))
	if req.VNCPassword != nil {
		p := *req.VNCPassword
		if p != "" || req.ClearVNCPassword {
			pwChanged = true
		}
		if p != "" {
			if err := validateVNCPassword(p); err != nil {
				return nil, err
			}
			newPw = p
		} else if req.ClearVNCPassword {
			newPw = ""
		} else {
			pwChanged = false
		}
	} else if req.ClearVNCPassword {
		pwChanged = true
		newPw = ""
	}
	if vncListen != old.VNCListen || newVNCPort != old.VNCStaticPort || pwChanged {
		if err := requiresStop("修改 VNC 配置"); err != nil {
			return nil, err
		}
		xmlDirty = true
	}
	next.VNCListen, next.VNCStaticPort = vncListen, newVNCPort

	newVideoModel := next.VideoModel
	if req.VideoModel != nil {
		newVideoModel = *req.VideoModel
	}
	newVideoMem := next.VideoMemoryKB
	if req.VideoMemoryKB != nil {
		newVideoMem = *req.VideoMemoryKB
	}
	newVideoHeads := next.VideoHeads
	if req.VideoHeads != nil {
		newVideoHeads = *req.VideoHeads
	}
	vmModel, vmMem, vmHeads, err := validateVideoConfig(newVideoModel, newVideoMem, newVideoHeads)
	if err != nil {
		return nil, err
	}
	if vmModel != old.VideoModel || vmMem != old.VideoMemoryKB || vmHeads != old.VideoHeads {
		if err := requiresStop("修改显卡配置"); err != nil {
			return nil, err
		}
		xmlDirty = true
	}
	next.VideoModel, next.VideoMemoryKB, next.VideoHeads = vmModel, vmMem, vmHeads

	newUSBEnabled := next.USBEnabled
	if req.USBEnabled != nil {
		newUSBEnabled = *req.USBEnabled
	}
	newInputTablet := next.InputTablet
	if req.InputTablet != nil {
		newInputTablet = *req.InputTablet
	}
	newUSBDevices := next.USBDevices
	if req.USBDevices != nil {
		newUSBDevices, err = normalizeUSBDevices(*req.USBDevices)
		if err != nil {
			return nil, err
		}
	}
	if newUSBEnabled != old.USBEnabled || newInputTablet != old.InputTablet || !sameUSBDevices(newUSBDevices, old.USBDevices) {
		if err := requiresStop("修改 USB/输入设备"); err != nil {
			return nil, err
		}
		xmlDirty = true
	}
	next.USBEnabled, next.InputTablet, next.USBDevices = newUSBEnabled, newInputTablet, newUSBDevices

	// ---- disks ----
	var resizeActions []model.VMDisk // existing disks whose size grew
	if req.Disks != nil {
		specs := append([]model.VMDisk(nil), (*req.Disks)...)
		if len(specs) == 0 {
			return nil, fmt.Errorf("至少保留一块磁盘")
		}
		if len(specs) > 16 {
			return nil, fmt.Errorf("最多支持 16 块磁盘")
		}
		oldByPath := map[string]model.VMDisk{}
		for _, d := range old.Disks {
			oldByPath[d.Path] = d
		}
		newList := make([]model.VMDisk, 0, len(specs))
		seenPath := map[string]bool{}
		for i := range specs {
			d := specs[i]
			d.Path = strings.TrimSpace(d.Path)
			if d.ImageID != "" {
				d.ImageID = strings.TrimSpace(d.ImageID)
			}
			if err := s.validateDiskSpec(&d, i); err != nil {
				return nil, err
			}
			if d.Path != "" {
				prev, ok := oldByPath[d.Path]
				if !ok {
					return nil, fmt.Errorf("磁盘 %q 不属于该虚拟机", d.Path)
				}
				if seenPath[d.Path] {
					return nil, fmt.Errorf("磁盘 %q 重复", d.Path)
				}
				seenPath[d.Path] = true
				if d.Format != "" && prev.Format != "" && d.Format != prev.Format {
					return nil, fmt.Errorf("不能修改已有磁盘的格式")
				}
				// Backing image cannot be changed for an existing disk.
				d.ImageID = prev.ImageID
				if d.SizeGiB < prev.SizeGiB {
					return nil, fmt.Errorf("磁盘 %s 只能扩容，不能缩容（当前 %d GiB）", d.TargetDev, prev.SizeGiB)
				}
				structural := d.Bus != prev.Bus || d.Cache != prev.Cache || d.IO != prev.IO ||
					d.Discard != prev.Discard || d.Readonly != prev.Readonly
				if structural && active {
					return nil, fmt.Errorf("虚拟机正在运行，修改磁盘总线/缓存/IO 选项需要先关机")
				}
				if structural {
					xmlDirty = true
				}
				if active && d.SizeGiB != prev.SizeGiB && d.Format != "qcow2" && prev.Format != "qcow2" {
					return nil, fmt.Errorf("运行中仅支持扩容 qcow2 磁盘")
				}
				d.Path = prev.Path
				d.ImageID = prev.ImageID
				if d.Bus == prev.Bus && prev.TargetDev != "" {
					d.TargetDev = prev.TargetDev
				} else {
					d.TargetDev = ""
				}
				if d.SizeGiB > prev.SizeGiB {
					resizeActions = append(resizeActions, model.VMDisk{Path: prev.Path, SizeGiB: d.SizeGiB, TargetDev: prev.TargetDev, Format: prev.Format})
				}
			} else {
				if active {
					return nil, fmt.Errorf("虚拟机正在运行，添加磁盘需要先关机")
				}
				img, err := s.resolveDiskImage(&d, i)
				if err != nil {
					return nil, err
				}
				path := s.allocateDiskPath(next.ID, ifElse(i == 0 && len(old.Disks) == 0, 0, 1), d.Format)
				backing := ""
				if img != nil {
					backing = img.Path
					d.ImageID = img.ID
				}
				if err := s.qemuCreateDiskFmt(path, d.SizeGiB, d.Format, backing); err != nil {
					cleanup()
					return nil, err
				}
				cleanupFiles = append(cleanupFiles, path)
				d.Path = path
				d.TargetDev = ""
				xmlDirty = true
			}
			newList = append(newList, d)
		}
		// Removed disks.
		newPaths := map[string]bool{}
		for _, d := range newList {
			newPaths[d.Path] = true
		}
		for _, prev := range old.Disks {
			if !newPaths[prev.Path] {
				if active {
					cleanup()
					return nil, fmt.Errorf("虚拟机正在运行，移除磁盘需要先关机")
				}
				removeFiles = append(removeFiles, prev.Path)
				xmlDirty = true
			}
		}
		targets := vmhost.DiskTargetDevs(newList)
		for i := range newList {
			if newList[i].TargetDev == "" {
				newList[i].TargetDev = targets[i]
			}
		}
		next.Disks = newList
	}

	// ---- NICs ----
	if req.NICs != nil {
		nics, err := s.validateNICsForRequest(*req.NICs, next.ID, old.NICs)
		if err != nil {
			return nil, err
		}
		if !sameNICs(nics, old.NICs) {
			if err := requiresStop("修改网卡配置"); err != nil {
				return nil, err
			}
			xmlDirty = true
			oldTaps := map[string]bool{}
			for _, n := range old.NICs {
				oldTaps[n.TapName] = true
			}
			newTaps := map[string]bool{}
			for _, n := range nics {
				newTaps[n.TapName] = true
			}
			for _, n := range old.NICs {
				if !newTaps[n.TapName] {
					removedTaps = append(removedTaps, n.TapName)
				}
			}
			for _, n := range nics {
				if !oldTaps[n.TapName] {
					if err := s.app.Net.WriteTapMapping(n.TapName, n.Network); err != nil {
						cleanup()
						return nil, fmt.Errorf("写入 tap 网桥映射失败: %w", err)
					}
					addedTaps = append(addedTaps, n.TapName)
				}
			}
		} else {
			// Even when the list is unchanged, make sure mappings exist.
			for _, n := range nics {
				_ = s.app.Net.WriteTapMapping(n.TapName, n.Network)
			}
		}
		next.NICs = nics
	}

	// ---- cloud-init ----
	if req.CloudInit != nil {
		ciReq, err := normalizeCloudInitConfig(req.CloudInit, next.Name)
		if err != nil {
			return nil, err
		}
		oldCI := old.CloudInit
		oldEnabled := oldCI != nil && oldCI.Enabled
		changed := oldEnabled != ciReq.Enabled
		if !changed && ciReq.Enabled {
			changed = oldCI == nil || oldCI.Hostname != ciReq.Hostname || oldCI.Username != ciReq.Username ||
				!sameStringSlice(oldCI.SSHKeys, ciReq.SSHKeys)
		}
		if ciReq.Password != "" || req.ClearCloudInitPassword {
			changed = true
		}
		if changed || req.ClearCloudInitPassword {
			if err := requiresStop("修改 cloud-init 配置"); err != nil {
				return nil, err
			}
			xmlDirty = true
			oldSecret := readSecret(s.cloudInitSecretPath(next.ID))
			newSecret := oldSecret
			if req.ClearCloudInitPassword {
				newSecret = ""
			}
			if ciReq.Password != "" {
				newSecret = ciReq.Password
			}
			cloudSecretOld = oldSecret
			if newSecret != oldSecret || req.ClearCloudInitPassword {
				cloudSecretTouched = true
			}
			next.CloudInit = &model.VMCloudInit{
				Enabled: ciReq.Enabled, Hostname: ciReq.Hostname, Username: ciReq.Username,
				SSHKeys: ciReq.SSHKeys, PasswordSet: newSecret != "",
			}
			if ciReq.Enabled {
				if newSecret != "" {
					if err := writeSecret(s.cloudInitSecretPath(next.ID), newSecret); err != nil {
						cleanup()
						return nil, fmt.Errorf("保存 cloud-init 密码失败: %w", err)
					}
					if newSecret != oldSecret {
						newSecrets = append(newSecrets, s.cloudInitSecretPath(next.ID))
					}
				} else {
					_ = os.Remove(s.cloudInitSecretPath(next.ID))
					newSecrets = append(newSecrets, s.cloudInitSecretPath(next.ID))
				}
				if err := s.generateCloudInitSeed(next, newSecret); err != nil {
					rollbackSecret(s.cloudInitSecretPath(next.ID), oldSecret)
					cleanup()
					return nil, err
				}
			} else {
				next.CloudInit.SeedPath = ""
				_ = os.RemoveAll(s.cloudInitDir(next.ID))
				_ = os.Remove(s.cloudInitSecretPath(next.ID))
			}
		}
	} else if req.ClearCloudInitPassword {
		if err := requiresStop("清除 cloud-init 密码"); err != nil {
			return nil, err
		}
		xmlDirty = true
		oldSecret := readSecret(s.cloudInitSecretPath(next.ID))
		cloudSecretOld = oldSecret
		cloudSecretTouched = true
		_ = os.Remove(s.cloudInitSecretPath(next.ID))
		if next.CloudInit != nil {
			next.CloudInit.PasswordSet = false
			if next.CloudInit.Enabled {
				if err := s.generateCloudInitSeed(next, ""); err != nil {
					rollbackSecret(s.cloudInitSecretPath(next.ID), oldSecret)
					return nil, err
				}
			}
		}
	}

	next.UpdatedAt = time.Now()
	s.normalizeVMConfig(next)

	// Active live operations before redefining persistent XML.
	if active && memChanged {
		if err := s.app.LV.SetMemoryLive(old.Name, next.MemoryMiB); err != nil {
			cleanup()
			return nil, fmt.Errorf("在线调整内存（balloon）失败: %w", err)
		}
	}
	if active && len(resizeActions) > 0 {
		for _, ra := range resizeActions {
			target := ra.TargetDev
			if target == "" {
				// Find current target from old disks by path.
				for _, od := range old.Disks {
					if od.Path == ra.Path {
						target = od.TargetDev
						break
					}
				}
			}
			if target == "" {
				cleanup()
				return nil, fmt.Errorf("无法确定磁盘 %s 的目标设备名", ra.Path)
			}
			if err := s.app.LV.BlockResize(old.Name, target, uint64(ra.SizeGiB)*(1<<30)); err != nil {
				cleanup()
				return nil, fmt.Errorf("在线扩容磁盘失败: %w", err)
			}
		}
	}
	if !active && len(resizeActions) > 0 {
		for _, ra := range resizeActions {
			if err := s.qemuResizeDisk(ra.Path, ra.SizeGiB); err != nil {
				cleanup()
				return nil, err
			}
		}
	}

	// Apply VNC backend password change.
	if pwChanged {
		vncSecretOld = readSecret(s.vncBackendSecretPath(next.ID))
		vncSecretTouched = true
		if err := writeSecret(s.vncBackendSecretPath(next.ID), newPw); err != nil {
			cleanup()
			return nil, fmt.Errorf("保存 VNC 密码失败: %w", err)
		}
		next.VNCPasswordSet = newPw != ""
		if newPw == "" {
			clearSecrets = append(clearSecrets, s.vncBackendSecretPath(next.ID))
		}
	}
	// UEFI NVRAM preparation.
	oldNVRAM := ""
	if strings.EqualFold(old.Firmware, "uefi") {
		oldNVRAM = s.nvramPath(next.ID)
	}
	if strings.EqualFold(next.Firmware, "uefi") {
		_, vars, err := s.ovmfPaths()
		if err != nil {
			cleanup()
			return nil, err
		}
		if _, err := s.ensureNVRAM(next.ID, vars); err != nil {
			cleanup()
			return nil, err
		}
		if oldNVRAM == "" {
			cleanupNVRAM = s.nvramPath(next.ID)
		}
	} else if oldNVRAM != "" {
		// Remove NVRAM after successful save below.
		removeFiles = append(removeFiles, oldNVRAM)
	}

	if domainExists && xmlDirty {
		if err := s.app.LV.Define(vmhost.BuildDomainXML(s.domainSpecFor(next, next.ISOFirstBoot))); err != nil {
			cleanup()
			// Best effort restore live memory if we already changed it.
			if active && memChanged {
				_ = s.app.LV.SetMemoryLive(old.Name, old.MemoryMiB)
			}
			return nil, fmt.Errorf("更新 libvirt 域配置失败: %w", err)
		}
	}
	// Commit metadata.
	oldCloned := cloneVM(old)
	s.vms[next.ID] = next
	if err := s.saveLocked(next); err != nil {
		s.vms[next.ID] = oldCloned
		s.normalizeVMConfig(oldCloned)
		cleanup()
		return nil, fmt.Errorf("保存虚拟机配置失败: %w", err)
	}
	for _, f := range removeFiles {
		_ = os.Remove(f)
	}
	for _, t := range removedTaps {
		s.app.Net.RemoveTapMapping(t)
	}
	for _, f := range clearSecrets {
		_ = os.Remove(f)
	}
	if next.CloudInit == nil || !next.CloudInit.Enabled {
		_ = os.Remove(s.cloudInitSecretPath(next.ID))
	}
	s.app.Events.Add("vm.updated", "info", "vm", next.ID, "更新虚拟机配置: "+next.Name, "")
	committed = true
	return s.cloneLocked(next), nil
}

func ifElse(cond bool, a, b int) int {
	if cond {
		return a
	}
	return b
}

// ---------------- snapshots ----------------

func (s *VMService) snapshotNVRAMPath(id, name string) string {
	return s.nvramPath(id) + "." + name + ".snap"
}

func (s *VMService) qemuSnapshotOp(op, snapshot, diskPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.QemuImg, "snapshot", op, snapshot, diskPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("qemu-img snapshot -%s %s 失败: %v: %s", op, snapshot, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *VMService) ListSnapshots(idOrName string) ([]model.VMSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	out := append([]model.VMSnapshot(nil), vm.Snapshots...)
	return out, nil
}

func (s *VMService) CreateSnapshot(idOrName string, req model.CreateSnapshotRequest) (*model.VMSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if !vmSnapshotNameRe.MatchString(req.Name) {
		return nil, fmt.Errorf("快照名称不合法（字母/数字开头，仅字母、数字、下划线、点、短横线，最长 63 字符）")
	}
	for _, sn := range vm.Snapshots {
		if sn.Name == req.Name {
			return nil, fmt.Errorf("快照 %q 已存在", req.Name)
		}
	}
	info, ierr := s.app.LV.Info(vm.Name)
	if ierr != nil && !vmhost.NotFound(ierr) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", ierr)
	}
	if info != nil && info.Active {
		return nil, fmt.Errorf("虚拟机运行中，创建快照需要先关机")
	}
	s.normalizeVMConfig(vm)
	if len(vm.Disks) == 0 {
		return nil, fmt.Errorf("虚拟机没有磁盘，无法创建快照")
	}
	for _, d := range vm.Disks {
		if d.Format != "qcow2" {
			return nil, fmt.Errorf("快照仅支持 qcow2 磁盘（%s 为 %s）", d.TargetDev, d.Format)
		}
	}
	var created []model.VMDisk
	for _, d := range vm.Disks {
		if err := s.qemuSnapshotOp("-c", req.Name, d.Path); err != nil {
			for _, prev := range created {
				_ = s.qemuSnapshotOp("-d", req.Name, prev.Path)
			}
			return nil, fmt.Errorf("创建快照失败: %w", err)
		}
		created = append(created, d)
	}
	if strings.EqualFold(vm.Firmware, "uefi") {
		if b, rerr := os.ReadFile(s.nvramPath(vm.ID)); rerr == nil {
			_ = os.WriteFile(s.snapshotNVRAMPath(vm.ID, req.Name), b, 0o644)
		}
	}
	now := time.Now()
	for i := range vm.Snapshots {
		vm.Snapshots[i].Current = false
	}
	sn := model.VMSnapshot{Name: req.Name, Description: req.Description, CreatedAt: now, Current: true}
	vm.Snapshots = append(vm.Snapshots, sn)
	if err := s.saveLocked(vm); err != nil {
		for _, d := range vm.Disks {
			_ = s.qemuSnapshotOp("-d", req.Name, d.Path)
		}
		return nil, fmt.Errorf("保存快照元数据失败: %w", err)
	}
	s.app.Events.Add("vm.snapshot_created", "info", "vm", vm.ID, "创建虚拟机快照: "+req.Name, req.Description)
	return &sn, nil
}

func (s *VMService) RevertSnapshot(idOrName, name string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	found := false
	for _, sn := range vm.Snapshots {
		if sn.Name == name {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("快照 %q 不存在", name)
	}
	info, ierr := s.app.LV.Info(vm.Name)
	if ierr != nil && !vmhost.NotFound(ierr) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", ierr)
	}
	if info != nil && info.Active {
		return nil, fmt.Errorf("虚拟机运行中，恢复快照需要先关机")
	}
	s.normalizeVMConfig(vm)
	for _, d := range vm.Disks {
		if d.Format != "qcow2" {
			return nil, fmt.Errorf("快照仅支持 qcow2 磁盘（%s 为 %s）", d.TargetDev, d.Format)
		}
		if err := s.qemuSnapshotOp("-a", name, d.Path); err != nil {
			return nil, fmt.Errorf("恢复快照失败: %w", err)
		}
	}
	if strings.EqualFold(vm.Firmware, "uefi") {
		if b, rerr := os.ReadFile(s.snapshotNVRAMPath(vm.ID, name)); rerr == nil {
			_ = os.WriteFile(s.nvramPath(vm.ID), b, 0o644)
		}
	}
	for i := range vm.Snapshots {
		vm.Snapshots[i].Current = vm.Snapshots[i].Name == name
	}
	vm.State = model.StateStopped
	vm.StateReason = "snapshot-reverted"
	vm.LastError = ""
	s.touch(vm)
	s.app.Events.Add("vm.snapshot_reverted", "warning", "vm", vm.ID, "恢复虚拟机快照: "+name, "")
	return s.cloneLocked(vm), nil
}

func (s *VMService) DeleteSnapshot(idOrName, name string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	found := false
	for _, sn := range vm.Snapshots {
		if sn.Name == name {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("快照 %q 不存在", name)
	}
	info, ierr := s.app.LV.Info(vm.Name)
	if ierr != nil && !vmhost.NotFound(ierr) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", ierr)
	}
	if info != nil && info.Active {
		return nil, fmt.Errorf("虚拟机运行中，删除快照需要先关机")
	}
	s.normalizeVMConfig(vm)
	for _, d := range vm.Disks {
		if d.Format != "qcow2" {
			return nil, fmt.Errorf("快照仅支持 qcow2 磁盘（%s 为 %s）", d.TargetDev, d.Format)
		}
		if err := s.qemuSnapshotOp("-d", name, d.Path); err != nil {
			return nil, fmt.Errorf("删除快照失败: %w", err)
		}
	}
	_ = os.Remove(s.snapshotNVRAMPath(vm.ID, name))
	kept := make([]model.VMSnapshot, 0, len(vm.Snapshots))
	for _, sn := range vm.Snapshots {
		if sn.Name != name {
			kept = append(kept, sn)
		}
	}
	vm.Snapshots = kept
	s.touch(vm)
	s.app.Events.Add("vm.snapshot_deleted", "warning", "vm", vm.ID, "删除虚拟机快照: "+name, "")
	return s.cloneLocked(vm), nil
}

// AutoStartVMs starts VMs marked autoStart during daemon/host boot.
func (s *VMService) AutoStartVMs() {
	s.mu.Lock()
	ids := make([]string, 0)
	for _, vm := range s.vms {
		if vm.AutoStart {
			ids = append(ids, vm.ID)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		vm, err := s.Get(id)
		if err != nil {
			continue
		}
		if vm.Runtime != nil && vm.Runtime.Active {
			continue
		}
		if _, err := s.Start(id); err != nil {
			s.mu.Lock()
			if cur, ok := s.vms[id]; ok {
				if cur.LastError == "" {
					cur.LastError = "自动启动失败: " + err.Error()
				}
			}
			s.mu.Unlock()
			if s.app.Logger != nil {
				s.app.Logger.Printf("WARN 自动启动虚拟机 %s 失败: %v", vm.Name, err)
			}
			s.app.Events.Add("vm.autostart_failed", "error", "vm", id, "自动启动虚拟机失败: "+vm.Name, err.Error())
		}
	}
}

// xmlEscape escapes a string for XML element/attribute content.
func xmlEscape(v string) string {
	var b bytes.Buffer
	for _, r := range v {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '\'':
			b.WriteString("&apos;")
		case '"':
			b.WriteString("&quot;")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}
