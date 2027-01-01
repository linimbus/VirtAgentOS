package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
	"virtagentos/internal/vmhost"
)

type VMService struct {
	app *App
	mu  sync.Mutex
	vms map[string]*model.VM
}

func NewVMService(app *App) *VMService {
	s := &VMService{app: app, vms: map[string]*model.VM{}}
	s.load()
	return s
}

func (s *VMService) load() {
	entries, err := os.ReadDir(s.app.Cfg.VMDir())
	if err != nil {
		return
	}
	for _, en := range entries {
		if en.IsDir() || filepath.Ext(en.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.app.Cfg.VMDir(), en.Name()))
		if err != nil {
			continue
		}
		var vm model.VM
		if json.Unmarshal(b, &vm) == nil && vm.ID != "" {
			vm.VNCShare.Auth = normalizeVNCAuth(vm.VNCShare.Auth)
			vm.VNCShare.PasswordSet = s.vncSharePasswordSet(vm.ID)
			s.normalizeVMConfig(&vm)
			cp := vm
			s.vms[vm.ID] = &cp
		}
	}
}

func cloneVM(vm *model.VM) *model.VM {
	if vm == nil {
		return nil
	}
	b, _ := json.Marshal(vm)
	var out model.VM
	_ = json.Unmarshal(b, &out)
	return &out
}

func (s *VMService) saveLocked(vm *model.VM) error {
	cp := cloneVM(vm)
	cp.Runtime = nil
	b, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(s.app.Cfg.VMDir(), vm.ID+".json"), b, 0o644)
}

func (s *VMService) Resolve(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resolveLocked(idOrName)
}

func (s *VMService) resolveLocked(idOrName string) (*model.VM, error) {
	if vm, ok := s.vms[idOrName]; ok {
		return vm, nil
	}
	for _, vm := range s.vms {
		if vm.Name == idOrName {
			return vm, nil
		}
	}
	return nil, fmt.Errorf("虚拟机 %q 不存在", idOrName)
}

func (s *VMService) cloneLocked(vm *model.VM) *model.VM {
	cp := cloneVM(vm)
	rt := vm.Runtime
	if rt != nil {
		rtc := *rt
		cp.Runtime = &rtc
	}
	return cp
}

func (s *VMService) Get(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	cp := s.cloneLocked(vm)
	s.mu.Unlock()
	s.refreshRuntime(cp)
	return cp, nil
}

// refreshRuntime attaches live libvirt runtime information to a VM clone without
// persisting it. State transitions are handled by SyncStates.
func (s *VMService) refreshRuntime(cp *model.VM) {
	info, err := s.app.LV.Info(cp.Name)
	if err != nil {
		if vmhost.NotFound(err) {
			cp.Runtime = &model.VMRuntime{State: model.StateUnknown, Active: false}
			cp.LastError = "libvirt 中未找到对应域定义"
		}
		return
	}
	cp.Runtime = info
	cp.VNCPort = info.VNCPort
	if info.Active || cp.State == model.StateRunning {
		cp.State = info.State
	}
}

func (s *VMService) List() []*model.VM {
	s.mu.Lock()
	list := make([]*model.VM, 0, len(s.vms))
	for _, vm := range s.vms {
		list = append(list, s.cloneLocked(vm))
	}
	s.mu.Unlock()
	for _, vm := range list {
		s.refreshRuntime(vm)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].CreatedAt.Before(list[j].CreatedAt) })
	return list
}

func (s *VMService) ReferencesToImage(imageID string) []model.ImageRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	refs := []model.ImageRef{}
	for _, vm := range s.vms {
		used := vm.ImageID == imageID
		if !used {
			for _, d := range vm.Disks {
				if d.ImageID == imageID {
					used = true
					break
				}
			}
		}
		if used {
			refs = append(refs, model.ImageRef{VMID: vm.ID, VMName: vm.Name, State: vm.State})
		}
	}
	return refs
}

func (s *VMService) VMTapMapping(name, bridge string) {
	_ = s.app.Net.WriteTapMapping(name, bridge)
}

func tapNameForID(id string) string {
	clean := strings.ReplaceAll(id, "-", "")
	if len(clean) > 8 {
		clean = clean[:8]
	}
	return "tap" + clean
}

func (s *VMService) qemuCreateDisk(diskPath, sizeGiB string, backing string) error {
	args := []string{"create", "-f", "qcow2"}
	if backing != "" {
		args = append(args, "-F", "qcow2", "-b", backing)
	}
	args = append(args, diskPath, sizeGiB+"G")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.app.Cfg.QemuImg, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("创建虚拟磁盘失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *VMService) bridgeNames() string {
	names := []string{}
	for _, br := range s.app.Net.ManagedBridges() {
		names = append(names, br.Name)
	}
	return strings.Join(names, ", ")
}

// Create provisions disks, defines the libvirt domain and persists metadata.
func (s *VMService) Create(ctx context.Context, req model.CreateVMRequest, h *TaskHandle) (*model.VM, error) {
	req.Name = strings.TrimSpace(req.Name)
	if !util.ValidVMName(req.Name) {
		return nil, errors.New("虚拟机名称不合法：需以字母或数字开头，仅包含字母、数字、下划线、点或短横线，最长 63 个字符")
	}
	if req.VCPUs == 0 && req.CPUSockets > 0 && req.CPUCores > 0 && req.CPUThreads > 0 {
		req.VCPUs = req.CPUSockets * req.CPUCores * req.CPUThreads
	}
	if req.VCPUs == 0 {
		req.VCPUs = 1
	}
	if req.MemoryMiB == 0 {
		req.MemoryMiB = 512
	}
	if req.MaxMemoryMiB == 0 {
		req.MaxMemoryMiB = req.MemoryMiB
	}
	if req.VCPUs < 1 || req.VCPUs > s.app.Cfg.MaxVCPUs {
		return nil, fmt.Errorf("vCPU 数量必须在 1 到 %d 之间", s.app.Cfg.MaxVCPUs)
	}
	if req.MemoryMiB < 128 || req.MemoryMiB > s.app.Cfg.MaxMemoryMiB {
		return nil, fmt.Errorf("内存大小必须在 128 到 %d MiB 之间", s.app.Cfg.MaxMemoryMiB)
	}
	if req.MaxMemoryMiB < req.MemoryMiB {
		return nil, fmt.Errorf("最大内存不能小于当前内存")
	}
	if req.MaxMemoryMiB > s.app.Cfg.MaxMemoryMiB {
		return nil, fmt.Errorf("最大内存不能超过 %d MiB", s.app.Cfg.MaxMemoryMiB)
	}
	cpuMode, cpuModel, err := validateCPUConfig(req.CPUMode, req.CPUModel, req.CPUSockets, req.CPUCores, req.CPUThreads, req.VCPUs)
	if err != nil {
		return nil, err
	}
	firmware := strings.ToLower(strings.TrimSpace(req.Firmware))
	if firmware == "" {
		firmware = "bios"
	}
	if !validFirmware(firmware) {
		return nil, fmt.Errorf("不支持的固件类型 %q（可选 bios/uefi）", firmware)
	}
	if firmware == "uefi" {
		if _, _, err := s.ovmfPaths(); err != nil {
			return nil, err
		}
	}
	bootOrder, err := validateBootOrder(req.BootOrder)
	if err != nil {
		return nil, err
	}
	vncListen, err := validateVNCListen(req.VNCListen)
	if err != nil {
		return nil, err
	}
	if vncListen == "" {
		vncListen = s.app.Cfg.VNCListen
	}
	if err := validateVNCStaticPort(req.VNCStaticPort); err != nil {
		return nil, err
	}
	if req.VNCPassword != "" {
		if err := validateVNCPassword(req.VNCPassword); err != nil {
			return nil, err
		}
	}
	videoModel, videoMem, videoHeads, err := validateVideoConfig(req.VideoModel, req.VideoMemoryKB, req.VideoHeads)
	if err != nil {
		return nil, err
	}
	usbDevices, err := normalizeUSBDevices(req.USBDevices)
	if err != nil {
		return nil, err
	}
	var ciReq *model.CloudInitConfig
	if req.CloudInit != nil {
		ciReq, err = normalizeCloudInitConfig(req.CloudInit, req.Name)
		if err != nil {
			return nil, err
		}
	}
	if req.Network == "" {
		req.Network = s.app.Cfg.Bridge
	}
	if len(req.PCIDevices) > 0 {
		normalized, err := s.app.PCI.Validate(req.PCIDevices)
		if err != nil {
			return nil, err
		}
		req.PCIDevices = normalized
	}
	isoPath := ""
	if strings.TrimSpace(req.ISOPath) != "" {
		isoPath, err = s.app.Files.ResolveISO(req.ISOPath)
		if err != nil {
			return nil, fmt.Errorf("ISO 镜像无效: %w", err)
		}
	}

	// Disks: legacy single-disk fields are mapped into Disks when the advanced
	// list is omitted.
	disks := append([]model.VMDisk(nil), req.Disks...)
	if len(disks) == 0 {
		size := req.DiskSizeGiB
		if size == 0 {
			size = s.app.Cfg.DefaultDiskSizeGiB
		}
		disks = []model.VMDisk{{
			SizeGiB: size, Format: "qcow2", Bus: "virtio", Discard: "ignore", ImageID: req.ImageID,
		}}
	}
	if len(disks) > 16 {
		return nil, fmt.Errorf("最多支持 16 块磁盘")
	}
	diskImages := make([]*model.Image, len(disks))
	for i := range disks {
		if strings.TrimSpace(disks[i].ImageID) != "" {
			disks[i].ImageID = strings.TrimSpace(disks[i].ImageID)
		}
		if err := s.validateDiskSpec(&disks[i], i); err != nil {
			return nil, err
		}
		img, err := s.resolveDiskImage(&disks[i], i)
		if err != nil {
			return nil, err
		}
		diskImages[i] = img
		if img != nil {
			disks[i].ImageID = img.ID
		}
	}

	id := util.NewUUID()
	// NICs + uniqueness checks (name, PCI, static VNC port, MAC).
	nics := append([]model.VMNIC(nil), req.NICs...)
	if len(nics) == 0 {
		nics = []model.VMNIC{{Network: req.Network, Model: "virtio"}}
	}
	s.mu.Lock()
	for _, existing := range s.vms {
		if existing.Name == req.Name {
			s.mu.Unlock()
			return nil, fmt.Errorf("虚拟机名称 %q 已存在", req.Name)
		}
		for _, wanted := range req.PCIDevices {
			for _, used := range existing.PCIDevices {
				if wanted == used {
					s.mu.Unlock()
					return nil, fmt.Errorf("PCI 设备 %s 已被虚拟机 %q 绑定，不能重复分配", wanted, existing.Name)
				}
			}
		}
	}
	if owner := s.staticPortInUseLocked(req.VNCStaticPort, id); owner != "" && req.VNCStaticPort != 0 {
		s.mu.Unlock()
		return nil, fmt.Errorf("VNC 端口 %d 已被虚拟机 %q 使用", req.VNCStaticPort, owner)
	}
	nics, err = s.validateNICsForRequest(nics, id, nil)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	serialLog := filepath.Join(s.app.Cfg.SerialDir(), id+".log")
	var cleanupFiles []string
	var cleanupTaps []string
	var cleanupSecrets []string
	var cleanupNVRAM bool
	cleanup := func() {
		for _, f := range cleanupFiles {
			_ = os.Remove(f)
		}
		for _, t := range cleanupTaps {
			s.app.Net.RemoveTapMapping(t)
		}
		for _, f := range cleanupSecrets {
			_ = os.Remove(f)
		}
		if cleanupNVRAM {
			_ = os.Remove(s.nvramPath(id))
		}
		_ = os.RemoveAll(s.cloudInitDir(id))
	}

	// Create disks.
	for i := range disks {
		path := s.allocateDiskPath(id, i, disks[i].Format)
		backing := ""
		if diskImages[i] != nil {
			backing = diskImages[i].Path
		}
		h.Update(10+i*2, "创建虚拟磁盘 "+path)
		if err := s.qemuCreateDiskFmt(path, disks[i].SizeGiB, disks[i].Format, backing); err != nil {
			cleanup()
			return nil, err
		}
		cleanupFiles = append(cleanupFiles, path)
		disks[i].Path = path
	}
	targets := vmhost.DiskTargetDevs(disks)
	for i := range disks {
		disks[i].TargetDev = targets[i]
	}
	if f, err := os.OpenFile(serialLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_ = f.Close()
	}
	cleanupFiles = append(cleanupFiles, serialLog)

	// Prepare tap mappings for all NICs.
	for _, n := range nics {
		if err := s.app.Net.WriteTapMapping(n.TapName, n.Network); err != nil {
			cleanup()
			return nil, fmt.Errorf("写入 tap 网桥映射失败: %w", err)
		}
		cleanupTaps = append(cleanupTaps, n.TapName)
	}

	now := time.Now()
	vm := &model.VM{
		ID:            id,
		Name:          req.Name,
		Description:   req.Description,
		VCPUs:         req.VCPUs,
		MemoryMiB:     req.MemoryMiB,
		MaxMemoryMiB:  req.MaxMemoryMiB,
		ISOPath:       isoPath,
		ISOFirstBoot:  isoPath != "",
		PCIDevices:    append([]string(nil), req.PCIDevices...),
		VNCListen:     vncListen,
		VNCShare:      model.VNCShareConfig{Auth: model.VNCShareAuthNone},
		State:         model.StateStopped,
		SerialLog:     serialLog,
		CreatedAt:     now,
		UpdatedAt:     now,
		Disks:         disks,
		NICs:          nics,
		Firmware:      firmware,
		CPUModel:      cpuModel,
		CPUMode:       cpuMode,
		CPUSockets:    req.CPUSockets,
		CPUCores:      req.CPUCores,
		CPUThreads:    req.CPUThreads,
		BootOrder:     bootOrder,
		BootMenu:      req.BootMenu,
		AutoStart:     req.AutoStart,
		VNCStaticPort: req.VNCStaticPort,
		VideoModel:    videoModel,
		VideoMemoryKB: videoMem,
		VideoHeads:    videoHeads,
		USBEnabled:    req.USBEnabled,
		InputTablet:   req.InputTablet,
		USBDevices:    usbDevices,
	}
	if req.VNCPassword != "" {
		if err := writeSecret(s.vncBackendSecretPath(id), req.VNCPassword); err != nil {
			cleanup()
			return nil, fmt.Errorf("保存 VNC 密码失败: %w", err)
		}
		cleanupSecrets = append(cleanupSecrets, s.vncBackendSecretPath(id))
		vm.VNCPasswordSet = true
	}
	if ciReq != nil {
		vm.CloudInit = &model.VMCloudInit{
			Enabled: ciReq.Enabled, Hostname: ciReq.Hostname, Username: ciReq.Username,
			SSHKeys: ciReq.SSHKeys, PasswordSet: ciReq.Password != "",
		}
		if ciReq.Password != "" {
			if err := writeSecret(s.cloudInitSecretPath(id), ciReq.Password); err != nil {
				cleanup()
				return nil, fmt.Errorf("保存 cloud-init 密码失败: %w", err)
			}
			cleanupSecrets = append(cleanupSecrets, s.cloudInitSecretPath(id))
		}
		if ciReq.Enabled {
			if err := s.generateCloudInitSeed(vm, ciReq.Password); err != nil {
				cleanup()
				return nil, err
			}
		}
	}
	if firmware == "uefi" {
		_, vars, err := s.ovmfPaths()
		if err != nil {
			cleanup()
			return nil, err
		}
		if _, err := s.ensureNVRAM(id, vars); err != nil {
			cleanup()
			return nil, err
		}
		cleanupNVRAM = true
	}
	s.normalizeVMConfig(vm)
	h.Update(55, "生成 libvirt 域配置并定义虚拟机")
	// Hold the lock across define + metadata save to avoid duplicate names.
	s.mu.Lock()
	if err := s.app.LV.Define(vmhost.BuildDomainXML(s.domainSpecFor(vm, vm.ISOFirstBoot))); err != nil {
		s.mu.Unlock()
		cleanup()
		return nil, fmt.Errorf("定义 libvirt 虚拟机失败: %w", err)
	}
	s.vms[id] = vm
	err = s.saveLocked(vm)
	cp := s.cloneLocked(vm)
	s.mu.Unlock()
	if err != nil {
		_ = s.app.LV.Undefine(vm.Name)
		cleanup()
		return nil, fmt.Errorf("保存虚拟机配置失败: %w", err)
	}
	s.app.Events.Add("vm.created", "info", "vm", vm.ID, "创建虚拟机 "+vm.Name, fmt.Sprintf("vcpus=%d memory=%d/%dMiB disks=%d(%dGiB) nics=%d firmware=%s iso=%s pci=%s", vm.VCPUs, vm.MemoryMiB, vm.MaxMemoryMiB, len(vm.Disks), vm.DiskSizeGiB, len(vm.NICs), vm.Firmware, vm.ISOPath, strings.Join(vm.PCIDevices, ",")))
	h.Update(95, "虚拟机已创建: "+vm.Name)
	return cp, nil
}

func (s *VMService) touch(vm *model.VM) {
	now := time.Now()
	vm.UpdatedAt = now
	_ = s.saveLocked(vm)
}

func (s *VMService) Start(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	info, err := s.app.LV.Info(vm.Name)
	if err != nil && !vmhost.NotFound(err) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", err)
	}
	if info != nil && info.Active {
		return s.cloneLocked(vm), fmt.Errorf("虚拟机 %s 已在运行", vm.Name)
	}
	// Re-ensure tap mapping and bridge before boot in case files were cleaned.
	if len(vm.NICs) == 0 {
		if err := s.app.Net.WriteTapMapping(vm.TapName, vm.Network); err != nil {
			return nil, fmt.Errorf("准备虚拟网卡失败: %w", err)
		}
	}
	for _, nic := range vm.NICs {
		if err := s.app.Net.WriteTapMapping(nic.TapName, nic.Network); err != nil {
			return nil, fmt.Errorf("准备虚拟网卡失败: %w", err)
		}
	}
	if err := s.app.LV.Start(vm.Name); err != nil {
		vm.LastError = "启动失败: " + err.Error()
		s.touch(vm)
		s.app.Events.Add("vm.start_failed", "error", "vm", vm.ID, "启动虚拟机失败: "+vm.Name, err.Error())
		return s.cloneLocked(vm), fmt.Errorf("启动虚拟机 %s 失败: %w", vm.Name, err)
	}
	// The first boot from an attached ISO uses the CD-ROM-first boot order.
	// Immediately switch the persistent (inactive) definition to disk-first so
	// that a guest reboot after installation boots the installed OS while the
	// live boot keeps using the CD-ROM. The ISO stays attached for installers
	// that re-read their own medium until explicitly ejected.
	if vm.ISOFirstBoot && vm.ISOPath != "" {
		if derr := s.app.LV.Define(vmhost.BuildDomainXML(s.domainSpecFor(vm, false))); derr != nil {
			s.app.Events.Add("vm.iso_boot_warning", "warning", "vm", vm.ID, "切换首次 ISO 启动后的磁盘优先引导失败: "+vm.Name, derr.Error())
		} else {
			vm.ISOFirstBoot = false
		}
	}
	vm.State = model.StateRunning
	vm.StateReason = ""
	vm.LastError = ""
	if info2, ierr := s.app.LV.Info(vm.Name); ierr == nil {
		vm.VNCPort = info2.VNCPort
		vm.Runtime = info2
	}
	s.touch(vm)
	s.app.Events.Add("vm.started", "info", "vm", vm.ID, "启动虚拟机 "+vm.Name, "")
	return s.cloneLocked(vm), nil
}

func (s *VMService) Stop(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	info, err := s.app.LV.Info(vm.Name)
	if err != nil {
		if vmhost.NotFound(err) {
			return nil, fmt.Errorf("虚拟机 %s 的 libvirt 域定义不存在", vm.Name)
		}
		return nil, err
	}
	if !info.Active {
		return s.cloneLocked(vm), fmt.Errorf("虚拟机 %s 未在运行", vm.Name)
	}
	if err := s.app.LV.Shutdown(vm.Name); err != nil {
		vm.LastError = "关机失败: " + err.Error()
		s.touch(vm)
		return s.cloneLocked(vm), fmt.Errorf("向虚拟机 %s 发送关机请求失败: %w", vm.Name, err)
	}
	vm.State = model.StateShutdown
	vm.StateReason = "shutdown-requested"
	s.touch(vm)
	s.app.Events.Add("vm.stop_requested", "info", "vm", vm.ID, "向虚拟机 "+vm.Name+" 发送优雅关机请求", "")
	return s.cloneLocked(vm), nil
}

func (s *VMService) ForceStop(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	info, err := s.app.LV.Info(vm.Name)
	if err != nil {
		if vmhost.NotFound(err) {
			return nil, fmt.Errorf("虚拟机 %s 的 libvirt 域定义不存在", vm.Name)
		}
		return nil, err
	}
	if !info.Active {
		return s.cloneLocked(vm), fmt.Errorf("虚拟机 %s 未在运行", vm.Name)
	}
	if err := s.app.LV.Destroy(vm.Name); err != nil {
		vm.LastError = "强制停止失败: " + err.Error()
		s.touch(vm)
		s.app.Events.Add("vm.force_stop_failed", "error", "vm", vm.ID, "强制停止虚拟机失败: "+vm.Name, err.Error())
		return s.cloneLocked(vm), fmt.Errorf("强制停止虚拟机 %s 失败: %w", vm.Name, err)
	}
	vm.State = model.StateStopped
	vm.StateReason = "destroyed"
	vm.Runtime = nil
	s.touch(vm)
	s.app.Events.Add("vm.force_stopped", "warning", "vm", vm.ID, "强制停止虚拟机 "+vm.Name, "")
	return s.cloneLocked(vm), nil
}

func (s *VMService) Reboot(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	info, err := s.app.LV.Info(vm.Name)
	if err != nil {
		return nil, err
	}
	if !info.Active {
		return s.cloneLocked(vm), fmt.Errorf("虚拟机 %s 未在运行，无法重启", vm.Name)
	}
	if err := s.app.LV.Reboot(vm.Name); err != nil {
		vm.LastError = "重启失败: " + err.Error()
		s.touch(vm)
		return s.cloneLocked(vm), fmt.Errorf("重启虚拟机 %s 失败: %w", vm.Name, err)
	}
	vm.State = model.StateRunning
	vm.StateReason = "reboot-requested"
	s.touch(vm)
	s.app.Events.Add("vm.rebooted", "info", "vm", vm.ID, "重启虚拟机 "+vm.Name, "")
	return s.cloneLocked(vm), nil
}

// EjectISO ejects the attached installation ISO. On a running VM the optical
// media is ejected live; the persistent definition is updated without the
// CD-ROM so future boots only use the hard disk.
func (s *VMService) EjectISO(idOrName string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}
	if vm.ISOPath == "" {
		return s.cloneLocked(vm), fmt.Errorf("虚拟机 %s 未挂载 ISO 镜像", vm.Name)
	}
	info, ierr := s.app.LV.Info(vm.Name)
	if ierr != nil && !vmhost.NotFound(ierr) {
		return nil, fmt.Errorf("查询虚拟机状态失败: %w", ierr)
	}
	wasActive := info != nil && info.Active
	if wasActive {
		ejectXML := `<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><target dev='sda' bus='sata'/><readonly/></disk>`
		if uerr := s.app.LV.UpdateDeviceLive(vm.Name, ejectXML); uerr != nil {
			return s.cloneLocked(vm), fmt.Errorf("弹出 ISO 失败（可先关闭虚拟机再试）: %w", uerr)
		}
	}
	oldISO := vm.ISOPath
	vm.ISOPath = ""
	vm.ISOFirstBoot = false
	if info != nil && !vmhost.NotFound(ierr) {
		if derr := s.app.LV.Define(vmhost.BuildDomainXML(s.domainSpecFor(vm, false))); derr != nil {
			vm.ISOPath = oldISO
			return s.cloneLocked(vm), fmt.Errorf("更新 libvirt 域配置失败: %w", derr)
		}
	}
	s.touch(vm)
	s.app.Events.Add("vm.iso_ejected", "info", "vm", vm.ID, "已弹出虚拟机 ISO: "+vm.Name, oldISO)
	return s.cloneLocked(vm), nil
}

func (s *VMService) Delete(idOrName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return err
	}
	exists, lerr := s.app.LV.Exists(vm.Name)
	if lerr != nil {
		return fmt.Errorf("检查 libvirt 域失败: %w", lerr)
	}
	if exists {
		info, ierr := s.app.LV.Info(vm.Name)
		if ierr == nil && info.Active {
			if derr := s.app.LV.Destroy(vm.Name); derr != nil {
				return fmt.Errorf("删除前强制停止虚拟机失败: %w", derr)
			}
		}
		_ = s.app.LV.DeleteAllSnapshots(vm.Name)
		if uerr := s.app.LV.Undefine(vm.Name); uerr != nil {
			return fmt.Errorf("取消 libvirt 域定义失败: %w", uerr)
		}
	}
	if len(vm.Disks) == 0 {
		_ = os.Remove(vm.DiskPath)
	}
	for _, d := range vm.Disks {
		_ = os.Remove(d.Path)
	}
	_ = os.Remove(vm.SerialLog)
	_ = os.Remove(s.app.Cfg.VNCSecretFile(vm.ID))
	_ = os.Remove(s.vncBackendSecretPath(vm.ID))
	_ = os.Remove(s.cloudInitSecretPath(vm.ID))
	_ = os.RemoveAll(s.cloudInitDir(vm.ID))
	_ = os.Remove(s.nvramPath(vm.ID))
	if matches, gerr := filepath.Glob(s.nvramPath(vm.ID) + ".*.snap"); gerr == nil {
		for _, m := range matches {
			_ = os.Remove(m)
		}
	}
	if s.app.VNCShare != nil {
		s.app.VNCShare.Remove(vm.ID)
	}
	if len(vm.NICs) == 0 {
		s.app.Net.RemoveTapMapping(vm.TapName)
	}
	for _, n := range vm.NICs {
		s.app.Net.RemoveTapMapping(n.TapName)
	}
	delete(s.vms, vm.ID)
	_ = os.Remove(filepath.Join(s.app.Cfg.VMDir(), vm.ID+".json"))
	s.app.Events.Add("vm.deleted", "warning", "vm", vm.ID, "删除虚拟机 "+vm.Name, "")
	return nil
}

// SyncStates reconciles persisted VM state with libvirt and emits lifecycle events.
func (s *VMService) SyncStates() {
	type syncItem struct {
		vm    *model.VM
		state string
	}
	s.mu.Lock()
	list := make([]syncItem, 0, len(s.vms))
	for _, vm := range s.vms {
		list = append(list, syncItem{vm: vm, state: vm.State})
	}
	s.mu.Unlock()
	for _, item := range list {
		vm := item.vm
		info, err := s.app.LV.Info(vm.Name)
		if err != nil {
			if vmhost.NotFound(err) {
				s.mu.Lock()
				if cur, ok := s.vms[vm.ID]; ok && cur.State == item.state {
					if cur.State != model.StateUnknown && cur.State != model.StateStopped {
						cur.LastError = "libvirt 中未找到对应域定义"
						cur.State = model.StateUnknown
						cur.UpdatedAt = time.Now()
						s.touch(cur)
					}
				}
				s.mu.Unlock()
			}
			continue
		}
		s.mu.Lock()
		cur, ok := s.vms[vm.ID]
		if !ok || cur.State != item.state {
			// A lifecycle/API operation changed the state after libvirt was
			// sampled; discard the stale observation instead of overwriting it.
			s.mu.Unlock()
			continue
		}
		prev := cur.State
		newState := info.State
		if prev != newState {
			cur.State = newState
			cur.StateReason = info.Reason
			if info.Active {
				cur.VNCPort = info.VNCPort
			}
			switch newState {
			case model.StateCrashed:
				cur.LastError = "虚拟机异常退出（libvirt 检测到 crashed）"
				s.app.Events.Add("vm.crashed", "error", "vm", cur.ID, "虚拟机异常退出: "+cur.Name, "state: "+prev+" -> "+newState+"; reason="+info.Reason)
				s.app.Audit.Record("system", "vm.crashed", "vm", cur.ID, map[string]any{"name": cur.Name, "from": prev, "to": newState}, nil, "")
			case model.StateFailed:
				cur.LastError = "虚拟机运行失败（libvirt 报告 failed）"
				s.app.Events.Add("vm.failed", "error", "vm", cur.ID, "虚拟机运行失败: "+cur.Name, "state: "+prev+" -> "+newState+"; reason="+info.Reason)
			case model.StateStopped:
				if cur.LastError == "" || !strings.Contains(cur.LastError, "异常") {
					cur.LastError = ""
				}
				s.app.Events.Add("vm.state_changed", "info", "vm", cur.ID, fmt.Sprintf("虚拟机 %s 状态变化: %s -> %s", cur.Name, prev, newState), "reason="+info.Reason)
			default:
				s.app.Events.Add("vm.state_changed", "info", "vm", cur.ID, fmt.Sprintf("虚拟机 %s 状态变化: %s -> %s", cur.Name, prev, newState), "reason="+info.Reason)
			}
			s.touch(cur)
		}
		cur.Runtime = nil
		s.mu.Unlock()
	}
}

type ConsoleInfo struct {
	VMID      string `json:"vmId"`
	VMName    string `json:"vmName"`
	State     string `json:"state"`
	Active    bool   `json:"active"`
	Type      string `json:"type"`
	Transport string `json:"transport"`
	Proxy     bool   `json:"proxy"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	VNCURI    string `json:"vncUri,omitempty"`
	VNCWS     string `json:"vncWebSocketPath"`
	Listen    string `json:"listen,omitempty"`
	SerialLog string `json:"serialLog"`
}

func (s *VMService) Console(idOrName, requestHost string) (*ConsoleInfo, error) {
	vm, err := s.Get(idOrName)
	if err != nil {
		return nil, err
	}
	port := 0
	listen := vm.VNCListen
	active := false
	if vm.Runtime != nil {
		port = vm.Runtime.VNCPort
		active = vm.Runtime.Active
	}
	if active && (port == 0 || listen == "") {
		if xmlDesc, xerr := s.app.LV.DomainXML(vm.Name); xerr == nil {
			p, l := vmhost.ParseVNC(xmlDesc)
			if p > 0 {
				port = p
			}
			if l != "" {
				listen = l
			}
		}
	}
	if listen == "" {
		listen = s.app.Cfg.VNCListen
	}
	host := requestHost
	if host == "" {
		host = "127.0.0.1:8080"
	}
	wsPath := "/api/v1/vms/" + url.PathEscape(vm.ID) + "/vnc"
	ci := &ConsoleInfo{
		VMID: vm.ID, VMName: vm.Name, State: vm.State, Active: active,
		Type: "vnc", Transport: "websocket-rfb", Proxy: true,
		Host: host, Port: port, VNCWS: wsPath, Listen: listen, SerialLog: vm.SerialLog,
	}
	if active && port > 0 {
		ci.VNCURI = fmt.Sprintf("ws://%s%s", host, wsPath)
	}
	return ci, nil
}

// VNCTarget returns the local TCP address of the VNC server backing a running VM.
func (s *VMService) VNCTarget(idOrName string) (string, error) {
	vm, err := s.Get(idOrName)
	if err != nil {
		return "", err
	}
	if vm.Runtime == nil || !vm.Runtime.Active {
		return "", fmt.Errorf("虚拟机 %s 未在运行，无法打开 VNC 控制台", vm.Name)
	}
	port := vm.Runtime.VNCPort
	listen := vm.VNCListen
	if port <= 0 || listen == "" {
		xmlDesc, xerr := s.app.LV.DomainXML(vm.Name)
		if xerr != nil {
			return "", fmt.Errorf("读取虚拟机 %s 的 VNC 配置失败: %w", vm.Name, xerr)
		}
		p, l := vmhost.ParseVNC(xmlDesc)
		if p > 0 {
			port = p
		}
		if l != "" {
			listen = l
		}
	}
	if port <= 0 {
		return "", fmt.Errorf("虚拟机 %s 尚未分配 VNC 端口", vm.Name)
	}
	return net.JoinHostPort(vmhost.VNCConnectHost(listen), strconv.Itoa(port)), nil
}

func (s *VMService) Screenshot(idOrName string) ([]byte, string, error) {
	vm, err := s.Get(idOrName)
	if err != nil {
		return nil, "", err
	}
	if vm.Runtime == nil || !vm.Runtime.Active {
		return nil, "", fmt.Errorf("虚拟机 %s 未在运行，无法截图", vm.Name)
	}
	data, mime, err := s.screenshotViaVirsh(vm.Name)
	if err == nil {
		return data, mime, nil
	}
	// Fall back to the pure-Go libvirt RPC screenshot call if virsh is unavailable.
	if data2, mime2, lerr := s.app.LV.Screenshot(vm.Name); lerr == nil {
		if bytes.HasPrefix(data2, []byte("P6")) {
			if pngData, perr := ppmToPNG(data2); perr == nil {
				return pngData, "image/png", nil
			}
		}
		return data2, mime2, nil
	}
	return nil, "", err
}

func (s *VMService) SerialLogTail(idOrName string, maxBytes int64) (string, error) {
	vm, err := s.Resolve(idOrName)
	if err != nil {
		return "", err
	}
	if maxBytes <= 0 || maxBytes > 1024*1024 {
		maxBytes = 64 * 1024
	}
	f, err := os.Open(vm.SerialLog)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	off := int64(0)
	if st.Size() > maxBytes {
		off = st.Size() - maxBytes
	}
	if _, err := f.Seek(off, io.SeekStart); err != nil {
		return "", err
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
