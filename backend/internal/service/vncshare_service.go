package service

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"virtagentos/internal/model"
)

// VNCShareInfo is the API/UI view of a VM's external VNC link configuration
// together with its live listener status. It never contains the VNC password.
type VNCShareInfo struct {
	VMID           string `json:"vmId"`
	VMName         string `json:"vmName"`
	VMState        string `json:"vmState"`
	VMRunning      bool   `json:"vmRunning"`
	Enabled        bool   `json:"enabled"`
	Port           int    `json:"port"`
	Auth           string `json:"auth"`
	TLS            bool   `json:"tls"`
	PasswordSet    bool   `json:"passwordSet"`
	Listening      bool   `json:"listening"`
	Status         string `json:"status"`
	ListenAddress  string `json:"listenAddress,omitempty"`
	Host           string `json:"host,omitempty"`
	ConnectAddress string `json:"connectAddress,omitempty"`
	VNCURI         string `json:"vncUri,omitempty"`
	TLSFingerprint string `json:"tlsFingerprint,omitempty"`
	Error          string `json:"error,omitempty"`
	SuggestedPort  int    `json:"suggestedPort,omitempty"`
}

func (s *VMService) vncSharePassword(vmID string) string {
	b, err := os.ReadFile(s.app.Cfg.VNCSecretFile(vmID))
	if err != nil {
		return ""
	}
	return string(b)
}

func (s *VMService) vncSharePasswordSet(vmID string) bool {
	return s.vncSharePassword(vmID) != ""
}

func (s *VMService) writeVNCSharePassword(vmID, password string) error {
	path := s.app.Cfg.VNCSecretFile(vmID)
	if password == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return writeFileAtomic(path, []byte(password), 0o600)
}

func listenAddrPort(addr string) int {
	_, p, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err == nil {
		n, _ := strconv.Atoi(p)
		return n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(addr)); err == nil {
		return n
	}
	return 0
}

func advertisedVNCShareHost(listen, requestHost string) string {
	lh := strings.Trim(strings.TrimSpace(listen), "[]")
	if lh != "" && lh != "*" && lh != "0.0.0.0" && lh != "::" {
		return lh
	}
	h := strings.TrimSpace(requestHost)
	if h == "" {
		return "127.0.0.1"
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	h = strings.Trim(h, "[]")
	if h == "" || h == "0.0.0.0" || h == "::" || h == "*" {
		return "127.0.0.1"
	}
	return h
}

func (s *VMService) suggestVNCSharePort(vmID string) int {
	used := map[int]bool{}
	if apiPort := listenAddrPort(s.app.Cfg.Listen); apiPort > 0 {
		used[apiPort] = true
	}
	s.mu.Lock()
	for _, vm := range s.vms {
		if vm.ID != vmID && vm.VNCShare.Port > 0 {
			used[vm.VNCShare.Port] = true
		}
	}
	s.mu.Unlock()
	for p := 5900; p <= 65535; p++ {
		if used[p] {
			continue
		}
		if s.app.VNCShare == nil || s.app.VNCShare.PortAvailable(p) {
			return p
		}
	}
	return 0
}

// VNCShareInfo returns the persisted configuration and live status for a VM.
func (s *VMService) VNCShareInfo(idOrName, requestHost string) (*VNCShareInfo, error) {
	vm, err := s.Get(idOrName)
	if err != nil {
		return nil, err
	}
	cfg := vm.VNCShare
	cfg.Auth = normalizeVNCAuth(cfg.Auth)
	active := vm.Runtime != nil && vm.Runtime.Active
	st := VNCShareStatus{}
	if s.app.VNCShare != nil {
		st = s.app.VNCShare.Status(vm.ID)
	}
	info := &VNCShareInfo{
		VMID:          vm.ID,
		VMName:        vm.Name,
		VMState:       vm.State,
		VMRunning:     active,
		Enabled:       cfg.Enabled,
		Port:          cfg.Port,
		Auth:          cfg.Auth,
		TLS:           cfg.TLS,
		PasswordSet:   s.vncSharePasswordSet(vm.ID),
		Listening:     st.Listening,
		ListenAddress: st.ListenAddress,
		Error:         st.Error,
	}
	switch {
	case !cfg.Enabled:
		info.Status = "disabled"
	case st.Error != "":
		info.Status = "error"
	case !st.Listening:
		info.Status = "starting"
	case active:
		info.Status = "listening"
	default:
		info.Status = "vm-stopped"
	}
	if st.Listening && cfg.Port > 0 {
		host := advertisedVNCShareHost(s.app.Cfg.VNCShareListen, requestHost)
		info.Host = host
		info.ConnectAddress = net.JoinHostPort(host, strconv.Itoa(cfg.Port))
		info.VNCURI = "vnc://" + info.ConnectAddress
		if cfg.TLS && s.app.VNCShare != nil {
			info.TLSFingerprint = s.app.VNCShare.Fingerprint()
		}
	}
	if cfg.Port == 0 {
		info.SuggestedPort = s.suggestVNCSharePort(vm.ID)
	}
	return info, nil
}

// UpdateVNCShare validates and atomically applies a new external VNC listener
// configuration. Binding or persistence failures roll back to the old state.
func (s *VMService) UpdateVNCShare(idOrName string, req model.UpdateVNCShareRequest, requestHost string) (*model.VM, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	vm, err := s.resolveLocked(idOrName)
	if err != nil {
		return nil, err
	}

	auth := strings.ToLower(strings.TrimSpace(req.Auth))
	if auth == "" {
		auth = model.VNCShareAuthNone
	}
	if auth != model.VNCShareAuthNone && auth != model.VNCShareAuthPassword {
		return nil, fmt.Errorf("%w: 认证方式 %q 无效，仅支持 none 或 password", ErrVNCShareInvalid, req.Auth)
	}
	port := req.Port
	if req.Enabled {
		if port < 1024 || port > 65535 {
			return nil, fmt.Errorf("%w: 启用 VNC 开放链接时必须指定 1024-65535 之间的端口", ErrVNCShareInvalid)
		}
	} else if port != 0 && (port < 1024 || port > 65535) {
		return nil, fmt.Errorf("%w: VNC 开放端口必须在 1024-65535 之间", ErrVNCShareInvalid)
	}
	if req.ClearPassword && req.Password != "" {
		return nil, fmt.Errorf("%w: 不能同时设置新密码和清除密码", ErrVNCShareInvalid)
	}
	if len(req.Password) > 8 {
		return nil, fmt.Errorf("%w: VNC 密码长度不得超过 8 字节（经典 VNC 认证仅使用前 8 字节）", ErrVNCShareInvalid)
	}
	if auth == model.VNCShareAuthNone && req.Password != "" {
		return nil, fmt.Errorf("%w: 无认证模式不能设置密码", ErrVNCShareInvalid)
	}
	if port > 0 {
		if apiPort := listenAddrPort(s.app.Cfg.Listen); apiPort > 0 && port == apiPort {
			return nil, fmt.Errorf("%w: 端口 %d 与管理 API 端口冲突", ErrVNCSharePortUnavailable, port)
		}
		for _, other := range s.vms {
			if other.ID != vm.ID && other.VNCShare.Port == port {
				return nil, fmt.Errorf("%w: 端口 %d 已被虚拟机 %s 使用", ErrVNCSharePortUnavailable, port, other.Name)
			}
		}
	}

	oldCfg := vm.VNCShare
	oldCfg.Auth = normalizeVNCAuth(oldCfg.Auth)
	oldPwd := s.vncSharePassword(vm.ID)
	newPwd := oldPwd
	pwdChanged := false
	if req.Password != "" {
		newPwd = req.Password
		pwdChanged = true
	}
	if req.ClearPassword {
		newPwd = ""
		pwdChanged = true
	}
	if auth == model.VNCShareAuthPassword && newPwd == "" {
		return nil, fmt.Errorf("%w: 使用密码认证时必须设置 VNC 密码", ErrVNCShareInvalid)
	}

	newCfg := model.VNCShareConfig{
		Enabled:     req.Enabled,
		Port:        port,
		Auth:        auth,
		TLS:         req.TLS,
		PasswordSet: newPwd != "",
	}
	if s.app.VNCShare != nil {
		if err := s.app.VNCShare.Apply(vm.ID, vm.Name, newCfg, newPwd); err != nil {
			return nil, err
		}
	}
	rollback := func() {
		if pwdChanged {
			_ = s.writeVNCSharePassword(vm.ID, oldPwd)
		}
		if s.app.VNCShare != nil {
			_ = s.app.VNCShare.Apply(vm.ID, vm.Name, oldCfg, oldPwd)
		}
	}
	if pwdChanged {
		if err := s.writeVNCSharePassword(vm.ID, newPwd); err != nil {
			rollback()
			return nil, fmt.Errorf("保存 VNC 密码失败: %w", err)
		}
	}
	vm.VNCShare = newCfg
	vm.UpdatedAt = time.Now()
	if err := s.saveLocked(vm); err != nil {
		vm.VNCShare = oldCfg
		rollback()
		return nil, fmt.Errorf("保存 VNC 开放链接配置失败: %w", err)
	}
	if s.app.VNCShare != nil {
		s.app.VNCShare.ClearError(vm.ID)
	}
	details := fmt.Sprintf("port=%d auth=%s tls=%v passwordChanged=%v", newCfg.Port, newCfg.Auth, newCfg.TLS, pwdChanged)
	if newCfg.Enabled {
		s.app.Events.Add("vm.vnc_share.updated", "info", "vm", vm.ID,
			fmt.Sprintf("更新虚拟机 %s 的 VNC 开放链接（端口 %d）", vm.Name, newCfg.Port), details)
	} else {
		s.app.Events.Add("vm.vnc_share.disabled", "info", "vm", vm.ID,
			fmt.Sprintf("关闭虚拟机 %s 的 VNC 开放链接", vm.Name), details)
	}
	_ = requestHost // advertised host is computed on read for the caller's authority
	return s.cloneLocked(vm), nil
}
