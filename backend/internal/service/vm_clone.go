package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
	"virtagentos/internal/vmhost"
)

const cloneSourceShutdownWait = 5 * time.Second

func (s *VMService) qemuConvertDisk(ctx context.Context, src, dst, format string) error {
	if format == "" {
		format = "qcow2"
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, s.app.Cfg.QemuImg, "convert", "-f", format, "-O", format, src, dst)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("克隆磁盘 %s 失败: %v: %s", src, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s *VMService) markCloneSourceStopped(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.vms[id]; ok {
		cur.State = model.StateStopped
		cur.StateReason = "shutdown"
		cur.Runtime = nil
		cur.UpdatedAt = time.Now()
		_ = s.saveLocked(cur)
	}
}

// stopSourceForClone gracefully stops a running source VM and falls back to a
// forced stop after a short timeout. It returns true when the VM was running.
func (s *VMService) stopSourceForClone(ctx context.Context, src *model.VM) (bool, error) {
	info, ierr := s.app.LV.Info(src.Name)
	if ierr != nil {
		if vmhost.NotFound(ierr) {
			return false, nil
		}
		return false, fmt.Errorf("查询源虚拟机状态失败: %w", ierr)
	}
	if info == nil || !info.Active {
		return false, nil
	}
	_ = s.app.LV.Shutdown(src.Name)
	deadline := time.Now().Add(cloneSourceShutdownWait)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			_ = s.app.LV.Destroy(src.Name)
			s.markCloneSourceStopped(src.ID)
			return true, ctx.Err()
		default:
		}
		time.Sleep(250 * time.Millisecond)
		cur, e := s.app.LV.Info(src.Name)
		if e == nil && (cur == nil || !cur.Active) {
			s.markCloneSourceStopped(src.ID)
			s.app.Events.Add("vm.clone_source_stopped", "info", "vm", src.ID, "为离线克隆停止源虚拟机: "+src.Name, "graceful")
			return true, nil
		}
	}
	if err := s.app.LV.Destroy(src.Name); err != nil {
		return true, fmt.Errorf("强制停止源虚拟机失败: %w", err)
	}
	for i := 0; i < 25; i++ {
		cur, e := s.app.LV.Info(src.Name)
		if e == nil && (cur == nil || !cur.Active) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.markCloneSourceStopped(src.ID)
	s.app.Events.Add("vm.clone_source_stopped", "warning", "vm", src.ID, "为离线克隆强制停止源虚拟机: "+src.Name, "force")
	return true, nil
}

func (s *VMService) startCloneSource(src *model.VM) error {
	if _, err := s.Start(src.ID); err != nil {
		if s.app.Logger != nil {
			s.app.Logger.Printf("WARN 克隆后重新启动源虚拟机 %s 失败: %v", src.Name, err)
		}
		s.app.Events.Add("vm.clone_source_restart_failed", "error", "vm", src.ID, "克隆后重新启动源虚拟机失败: "+src.Name, err.Error())
		return err
	}
	s.app.Events.Add("vm.clone_source_restarted", "info", "vm", src.ID, "克隆后重新启动源虚拟机: "+src.Name, "")
	return nil
}

// Clone creates a standalone offline clone of a VM. If the source VM is
// running it is stopped first (graceful shutdown with forced fallback), and it
// is started again after the clone finishes (including on failure).
func (s *VMService) Clone(ctx context.Context, sourceID string, req model.CloneVMRequest, h *TaskHandle) (*model.VM, error) {
	req.Name = strings.TrimSpace(req.Name)
	req.Description = strings.TrimSpace(req.Description)
	if !util.ValidVMName(req.Name) {
		return nil, errors.New("虚拟机名称不合法：需以字母或数字开头，仅包含字母、数字、下划线、点或短横线，最长 63 个字符")
	}
	s.mu.Lock()
	srcPtr, err := s.resolveLocked(sourceID)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	for _, existing := range s.vms {
		if existing.Name == req.Name {
			s.mu.Unlock()
			return nil, fmt.Errorf("虚拟机名称 %q 已存在", req.Name)
		}
	}
	src := cloneVM(srcPtr)
	src.Runtime = nil
	s.normalizeVMConfig(src)
	s.mu.Unlock()

	if len(src.Disks) == 0 {
		return nil, fmt.Errorf("源虚拟机 %s 没有可克隆的磁盘", src.Name)
	}
	if len(src.NICs) == 0 {
		return nil, fmt.Errorf("源虚拟机 %s 没有可克隆的网卡配置", src.Name)
	}

	h.Update(3, "检查并停止源虚拟机 "+src.Name)
	wasRunning, stopErr := s.stopSourceForClone(ctx, src)
	restartDone := false
	defer func() {
		if wasRunning && !restartDone {
			_ = s.startCloneSource(src)
		}
	}()
	if stopErr != nil {
		return nil, stopErr
	}

	newID := util.NewUUID()
	now := time.Now()

	// Generate unique MAC/tap names for the clone's NICs.
	nicReqs := make([]model.VMNIC, 0, len(src.NICs))
	for _, n := range src.NICs {
		n.MAC = ""
		n.TapName = ""
		nicReqs = append(nicReqs, n)
	}
	s.mu.Lock()
	for _, existing := range s.vms {
		if existing.Name == req.Name {
			s.mu.Unlock()
			return nil, fmt.Errorf("虚拟机名称 %q 已存在", req.Name)
		}
	}
	newNICs, err := s.validateNICsForRequest(nicReqs, newID, nil)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}

	var createdFiles []string
	var createdSecrets []string
	var tapMappings []string
	cleanup := func() {
		for _, f := range createdFiles {
			_ = os.Remove(f)
		}
		for _, f := range createdSecrets {
			_ = os.Remove(f)
		}
		for _, t := range tapMappings {
			s.app.Net.RemoveTapMapping(t)
		}
		_ = os.RemoveAll(s.cloudInitDir(newID))
		_ = os.Remove(s.nvramPath(newID))
	}

	// Clone each disk with qemu-img convert (flattens backing chains so the
	// clone is standalone).
	newDisks := make([]model.VMDisk, 0, len(src.Disks))
	for i, d := range src.Disks {
		if d.Path == "" {
			cleanup()
			return nil, fmt.Errorf("源虚拟机第 %d 块磁盘路径为空", i+1)
		}
		if _, statErr := os.Stat(d.Path); statErr != nil {
			cleanup()
			return nil, fmt.Errorf("源虚拟机第 %d 块磁盘文件不可用: %w", i+1, statErr)
		}
		pct := 15 + int(float64(i)*55.0/float64(len(src.Disks)))
		h.Update(pct, fmt.Sprintf("克隆磁盘 %d/%d (%s)", i+1, len(src.Disks), d.Path))
		dst := s.allocateDiskPath(newID, i, d.Format)
		if err := s.qemuConvertDisk(ctx, d.Path, dst, d.Format); err != nil {
			cleanup()
			return nil, err
		}
		createdFiles = append(createdFiles, dst)
		nd := d
		nd.Path = dst
		nd.ImageID = ""
		newDisks = append(newDisks, nd)
	}

	serialLog := s.app.Cfg.SerialDir() + string(os.PathSeparator) + newID + ".log"
	if f, serr := os.OpenFile(serialLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); serr == nil {
		_ = f.Close()
		createdFiles = append(createdFiles, serialLog)
	} else {
		cleanup()
		return nil, fmt.Errorf("创建克隆虚拟机串口日志失败: %w", serr)
	}

	// Copy write-only secrets (cloud-init / VNC backend password).
	var cloneCI *model.VMCloudInit
	if src.CloudInit != nil {
		cloneCI = &model.VMCloudInit{
			Enabled:  src.CloudInit.Enabled,
			Hostname: src.CloudInit.Hostname,
			Username: src.CloudInit.Username,
			SSHKeys:  append([]string(nil), src.CloudInit.SSHKeys...),
		}
		if pw := readSecret(s.cloudInitSecretPath(src.ID)); pw != "" {
			if err := writeSecret(s.cloudInitSecretPath(newID), pw); err != nil {
				cleanup()
				return nil, fmt.Errorf("复制 cloud-init 密码失败: %w", err)
			}
			createdSecrets = append(createdSecrets, s.cloudInitSecretPath(newID))
			cloneCI.PasswordSet = true
		}
	}
	vncPw := readSecret(s.vncBackendSecretPath(src.ID))
	if vncPw != "" {
		if err := writeSecret(s.vncBackendSecretPath(newID), vncPw); err != nil {
			cleanup()
			return nil, fmt.Errorf("复制 VNC 密码失败: %w", err)
		}
		createdSecrets = append(createdSecrets, s.vncBackendSecretPath(newID))
	}

	desc := req.Description
	if desc == "" {
		desc = src.Description
	}
	clone := &model.VM{
		ID:             newID,
		Name:           req.Name,
		Description:    desc,
		VCPUs:          src.VCPUs,
		MemoryMiB:      src.MemoryMiB,
		MaxMemoryMiB:   src.MaxMemoryMiB,
		ISOPath:        src.ISOPath,
		ISOFirstBoot:   src.ISOFirstBoot,
		Disks:          newDisks,
		NICs:           newNICs,
		Firmware:       src.Firmware,
		CPUModel:       src.CPUModel,
		CPUMode:        src.CPUMode,
		CPUSockets:     src.CPUSockets,
		CPUCores:       src.CPUCores,
		CPUThreads:     src.CPUThreads,
		BootOrder:      append([]string(nil), src.BootOrder...),
		BootMenu:       src.BootMenu,
		AutoStart:      src.AutoStart,
		CloudInit:      cloneCI,
		VNCListen:      src.VNCListen,
		VNCStaticPort:  0,
		VNCPasswordSet: vncPw != "",
		VNCShare:       model.VNCShareConfig{Auth: model.VNCShareAuthNone},
		VideoModel:     src.VideoModel,
		VideoMemoryKB:  src.VideoMemoryKB,
		VideoHeads:     src.VideoHeads,
		USBEnabled:     src.USBEnabled,
		InputTablet:    src.InputTablet,
		USBDevices:     append([]model.USBDevice(nil), src.USBDevices...),
		SerialLog:      serialLog,
		State:          model.StateStopped,
		CreatedAt:      now,
		UpdatedAt:      now,
	}

	if cloneCI != nil && cloneCI.Enabled {
		if err := s.generateCloudInitSeed(clone, readSecret(s.cloudInitSecretPath(newID))); err != nil {
			cleanup()
			return nil, err
		}
	}
	if strings.EqualFold(src.Firmware, "uefi") {
		if b, rerr := os.ReadFile(s.nvramPath(src.ID)); rerr == nil {
			if werr := os.WriteFile(s.nvramPath(newID), b, 0o644); werr != nil {
				cleanup()
				return nil, fmt.Errorf("复制 UEFI NVRAM 失败: %w", werr)
			}
		} else {
			_, vars, oerr := s.ovmfPaths()
			if oerr != nil {
				cleanup()
				return nil, oerr
			}
			if _, eerr := s.ensureNVRAM(newID, vars); eerr != nil {
				cleanup()
				return nil, eerr
			}
		}
	}

	for _, n := range newNICs {
		if err := s.app.Net.WriteTapMapping(n.TapName, n.Network); err != nil {
			cleanup()
			return nil, fmt.Errorf("写入克隆网卡 tap 映射失败: %w", err)
		}
		tapMappings = append(tapMappings, n.TapName)
	}

	s.normalizeVMConfig(clone)
	h.Update(82, "生成克隆虚拟机配置并定义域")
	s.mu.Lock()
	for _, existing := range s.vms {
		if existing.Name == clone.Name {
			s.mu.Unlock()
			cleanup()
			return nil, fmt.Errorf("虚拟机名称 %q 已存在", clone.Name)
		}
	}
	if err := s.app.LV.Define(vmhost.BuildDomainXML(s.domainSpecFor(clone, clone.ISOFirstBoot))); err != nil {
		s.mu.Unlock()
		cleanup()
		return nil, fmt.Errorf("定义克隆虚拟机失败: %w", err)
	}
	s.vms[clone.ID] = clone
	saveErr := s.saveLocked(clone)
	var cp *model.VM
	if saveErr == nil {
		cp = s.cloneLocked(clone)
	} else {
		delete(s.vms, clone.ID)
	}
	s.mu.Unlock()
	if saveErr != nil {
		_ = s.app.LV.Undefine(clone.Name)
		cleanup()
		return nil, fmt.Errorf("保存克隆虚拟机配置失败: %w", saveErr)
	}

	s.app.Events.Add("vm.cloned", "info", "vm", clone.ID, "离线克隆虚拟机 "+clone.Name, "source="+src.Name+" ("+src.ID+")")
	h.Update(95, "重新启动源虚拟机 "+src.Name)
	var restartErr error
	if wasRunning {
		if err := s.startCloneSource(src); err != nil {
			restartErr = err
		} else {
			restartDone = true
		}
	}
	if restartErr != nil {
		h.Update(98, "克隆完成，但源虚拟机重新启动失败: "+restartErr.Error())
	} else {
		h.Update(99, "克隆完成: "+clone.Name)
	}
	return cp, nil
}
