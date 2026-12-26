package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

type BridgeConfig struct {
	Name      string    `json:"name"`
	CIDR      string    `json:"cidr"`
	Default   bool      `json:"default"`
	CreatedAt time.Time `json:"createdAt"`
}

type NetworkService struct {
	cfg     config.Config
	events  *EventLog
	mu      sync.Mutex
	managed map[string]BridgeConfig
}

func NewNetworkService(cfg config.Config, events *EventLog) *NetworkService {
	n := &NetworkService{cfg: cfg, events: events, managed: map[string]BridgeConfig{}}
	n.load()
	return n
}

func (n *NetworkService) load() {
	if b, err := os.ReadFile(n.cfg.BridgesFile()); err == nil {
		var list []BridgeConfig
		if json.Unmarshal(b, &list) == nil {
			for _, br := range list {
				n.managed[br.Name] = br
			}
		}
	}
	if _, ok := n.managed[n.cfg.Bridge]; !ok {
		n.managed[n.cfg.Bridge] = BridgeConfig{Name: n.cfg.Bridge, CIDR: n.cfg.BridgeCIDR, Default: true, CreatedAt: time.Now()}
	}
}

func (n *NetworkService) saveLocked() error {
	list := make([]BridgeConfig, 0, len(n.managed))
	for _, br := range n.managed {
		list = append(list, br)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(n.cfg.BridgesFile(), b, 0o644)
}

func (n *NetworkService) run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, n.cfg.IP, args...)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	if err != nil {
		if s != "" {
			return s, fmt.Errorf("%s %s: %v: %s", n.cfg.IP, strings.Join(args, " "), err, s)
		}
		return s, fmt.Errorf("%s %s: %w", n.cfg.IP, strings.Join(args, " "), err)
	}
	return s, nil
}

func (n *NetworkService) bridgeExists(name string) bool {
	_, err := n.run("link", "show", "dev", name)
	return err == nil
}

// EnsureDefaultBridge creates the default managed bridge if it does not exist.
func (n *NetworkService) EnsureDefaultBridge() error {
	n.mu.Lock()
	br, ok := n.managed[n.cfg.Bridge]
	n.mu.Unlock()
	if !ok {
		br = BridgeConfig{Name: n.cfg.Bridge, CIDR: n.cfg.BridgeCIDR, Default: true, CreatedAt: time.Now()}
	}
	return n.EnsureBridge(br.Name, br.CIDR)
}

func (n *NetworkService) EnsureBridge(name, cidr string) error {
	if !util.ValidBridgeName(name) {
		return fmt.Errorf("非法网桥名称 %q", name)
	}
	if cidr == "" {
		return errors.New("必须提供网桥网关 CIDR，例如 192.168.200.1/24")
	}
	created := false
	if !n.bridgeExists(name) {
		if _, err := n.run("link", "add", "name", name, "type", "bridge"); err != nil {
			return fmt.Errorf("创建网桥 %s 失败: %w", name, err)
		}
		created = true
	}
	if out, err := n.run("addr", "add", cidr, "dev", name); err != nil {
		if !strings.Contains(out, "File exists") && !strings.Contains(out, "exists") {
			return fmt.Errorf("配置网桥地址 %s 失败: %w", cidr, err)
		}
	}
	if _, err := n.run("link", "set", name, "up"); err != nil {
		return fmt.Errorf("启动网桥 %s 失败: %w", name, err)
	}
	n.mu.Lock()
	prev, exists := n.managed[name]
	if !exists || prev.CIDR != cidr {
		n.managed[name] = BridgeConfig{Name: name, CIDR: cidr, Default: name == n.cfg.Bridge, CreatedAt: time.Now()}
		_ = n.saveLocked()
	}
	n.mu.Unlock()
	if created && n.events != nil {
		n.events.Add("network.bridge.created", "info", "network", name, "创建桥接网络 "+name+" ("+cidr+")", "")
	}
	return nil
}

func (n *NetworkService) DeleteBridge(name string) error {
	if name == n.cfg.Bridge {
		return errors.New("默认桥接网络不能删除")
	}
	if !n.bridgeExists(name) {
		n.mu.Lock()
		delete(n.managed, name)
		_ = n.saveLocked()
		n.mu.Unlock()
		return nil
	}
	members, _ := n.run("link", "show", "master", name)
	if strings.TrimSpace(members) != "" {
		return fmt.Errorf("网桥 %s 上仍有接口绑定，无法删除", name)
	}
	if _, err := n.run("link", "del", name); err != nil {
		return fmt.Errorf("删除网桥 %s 失败: %w", name, err)
	}
	n.mu.Lock()
	delete(n.managed, name)
	_ = n.saveLocked()
	n.mu.Unlock()
	if n.events != nil {
		n.events.Add("network.bridge.deleted", "info", "network", name, "删除桥接网络 "+name, "")
	}
	return nil
}

func (n *NetworkService) ManagedBridges() []BridgeConfig {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]BridgeConfig, 0, len(n.managed))
	for _, b := range n.managed {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (n *NetworkService) IsValidNetwork(name string) bool {
	if name == "" {
		return false
	}
	n.mu.Lock()
	_, ok := n.managed[name]
	n.mu.Unlock()
	if ok {
		return true
	}
	if !util.ValidBridgeName(name) {
		return false
	}
	return n.bridgeExists(name)
}

type ipLink struct {
	IfName    string   `json:"ifname"`
	Flags     []string `json:"flags"`
	OperState string   `json:"operstate"`
	Address   string   `json:"address"`
	LinkType  string   `json:"link_type"`
	Master    string   `json:"master"`
	LinkInfo  *struct {
		InfoKind string `json:"info_kind"`
	} `json:"linkinfo"`
}

type ipAddr struct {
	IfName   string `json:"ifname"`
	AddrInfo []struct {
		Family    string `json:"family"`
		Local     string `json:"local"`
		PrefixLen int    `json:"prefixlen"`
	} `json:"addr_info"`
}

func (n *NetworkService) ipJSON(args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	full := append([]string{"-j"}, args...)
	cmd := exec.CommandContext(ctx, n.cfg.IP, full...)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", n.cfg.IP, strings.Join(full, " "), err)
	}
	return out, nil
}

// Status returns live bridge, interface and address information from iproute2.
func (n *NetworkService) Status() model.NetworkStatus {
	st := model.NetworkStatus{Bridges: []model.NetworkInfo{}, Interfaces: []model.HostLink{}, Checks: []model.NetCheck{}}
	var links []ipLink
	if b, err := n.ipJSON("-d", "link", "show"); err == nil {
		_ = json.Unmarshal(b, &links)
	}
	addrs := map[string][]string{}
	var addrList []ipAddr
	if b, err := n.ipJSON("addr", "show"); err == nil {
		_ = json.Unmarshal(b, &addrList)
	}
	for _, a := range addrList {
		for _, ai := range a.AddrInfo {
			addrs[a.IfName] = append(addrs[a.IfName], fmt.Sprintf("%s/%d", ai.Local, ai.PrefixLen))
		}
	}
	managed := map[string]BridgeConfig{}
	n.mu.Lock()
	for k, v := range n.managed {
		managed[k] = v
	}
	n.mu.Unlock()
	for _, l := range links {
		hl := model.HostLink{
			Name:      l.IfName,
			Type:      l.LinkType,
			State:     l.OperState,
			Master:    l.Master,
			MAC:       l.Address,
			Addresses: addrs[l.IfName],
		}
		if l.LinkInfo != nil && l.LinkInfo.InfoKind != "" {
			hl.Type = l.LinkInfo.InfoKind
		}
		if hl.Type == "" {
			hl.Type = "unknown"
		}
		st.Interfaces = append(st.Interfaces, hl)
		isBridge := hl.Type == "bridge"
		brCfg, isManaged := managed[l.IfName]
		if !isBridge && !isManaged {
			continue
		}
		var members []string
		if out, err := n.run("link", "show", "master", l.IfName); err == nil {
			for _, line := range strings.Split(out, "\n") {
				if line == "" {
					continue
				}
				// Example: "5: tapabc123: <BROADCAST,...> master va-br0 state UP ..."
				parts := strings.SplitN(line, ":", 3)
				if len(parts) >= 2 {
					name := strings.TrimSpace(parts[1])
					if at := strings.Index(name, "@"); at >= 0 {
						name = name[:at]
					}
					if name != "" && name != l.IfName {
						members = append(members, name)
					}
				}
			}
		}
		bridgeState := strings.ToLower(l.OperState)
		// A Linux bridge with no enslaved ports reports operstate DOWN /
		// NO-CARRIER even while administratively UP; report it as up so an
		// idle managed bridge is not flagged unhealthy.
		for _, f := range l.Flags {
			if f == "UP" {
				bridgeState = "up"
				break
			}
		}
		ni := model.NetworkInfo{
			Name:      l.IfName,
			State:     bridgeState,
			MAC:       l.Address,
			Addresses: addrs[l.IfName],
			Members:   members,
			Managed:   isManaged,
			CIDR:      brCfg.CIDR,
		}
		if ni.Members == nil {
			ni.Members = []string{}
		}
		if ni.Addresses == nil {
			ni.Addresses = []string{}
		}
		st.Bridges = append(st.Bridges, ni)
	}
	sort.Slice(st.Bridges, func(i, j int) bool { return st.Bridges[i].Name < st.Bridges[j].Name })
	st.Checks = n.checksLocked(st, managed)
	return st
}

func (n *NetworkService) checksLocked(st model.NetworkStatus, managed map[string]BridgeConfig) []model.NetCheck {
	checks := []model.NetCheck{}
	byName := map[string]model.NetworkInfo{}
	for _, b := range st.Bridges {
		byName[b.Name] = b
	}
	for name, cfgB := range managed {
		b, ok := byName[name]
		if !ok {
			checks = append(checks, model.NetCheck{Name: "bridge:" + name, OK: false, Message: "网桥不存在"})
			continue
		}
		up := strings.EqualFold(b.State, "up") || strings.EqualFold(b.State, "unknown")
		checks = append(checks, model.NetCheck{Name: "bridge:" + name, OK: up, Message: fmt.Sprintf("状态 %s，地址 %v", b.State, b.Addresses)})
		if cfgB.CIDR != "" && len(b.Addresses) == 0 {
			checks = append(checks, model.NetCheck{Name: "gateway:" + name, OK: false, Message: "网桥未配置网关地址 " + cfgB.CIDR})
		}
	}
	return checks
}

// WriteTapMapping tells the qemu-ifup helper which bridge a tap device belongs to.
func (n *NetworkService) WriteTapMapping(tap, bridge string) error {
	p := filepath.Join(n.cfg.TapMapDir(), tap)
	return os.WriteFile(p, []byte(bridge+"\n"), 0o644)
}

func (n *NetworkService) RemoveTapMapping(tap string) {
	_ = os.Remove(filepath.Join(n.cfg.TapMapDir(), tap))
}
