package service

import (
	"context"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
	"virtagentos/internal/vmhost"
)

type App struct {
	Cfg       config.Config
	LV        *vmhost.Client
	Events    *EventLog
	Audit     *AuditLog
	Tasks     *TaskManager
	Schedules *ScheduleService
	Auth      *AuthService
	Net       *NetworkService
	Images    *ImageService
	Files     *FileService
	PCI       *PCIService
	Monitor   *MonitorService
	VMs       *VMService
	VNCShare  *VNCShareManager
	Update    *UpdateService
	Version   string
	StartTime time.Time
	Logger    *log.Logger
}

func NewApp(cfg config.Config, logger *log.Logger) (*App, error) {
	if logger == nil {
		logger = log.Default()
	}
	if err := cfg.EnsureDirs(); err != nil {
		return nil, err
	}
	events := NewEventLog(cfg.EventsFile())
	audit := NewAuditLog(cfg.AuditFile())
	auth, err := NewAuthService(cfg.AuthFile(), cfg.AdminUser, cfg.AdminPassword)
	if err != nil {
		return nil, err
	}
	app := &App{
		Cfg:       cfg,
		LV:        vmhost.New(cfg.LibvirtSocket),
		Events:    events,
		Audit:     audit,
		Tasks:     NewTaskManager(cfg.TaskDir(), events),
		Auth:      auth,
		StartTime: time.Now(),
		Logger:    logger,
	}
	app.Net = NewNetworkService(cfg, events)
	app.Images = NewImageService(app)
	app.Files = NewFileService(cfg.FileRootClean())
	app.PCI = NewPCIService(cfg)
	app.VMs = NewVMService(app)
	app.VNCShare = NewVNCShareManager(app)
	app.VNCShare.Reconcile()
	app.Version = readVersionFile(cfg.VersionFile())
	app.Update = NewUpdateService(app)
	app.Update.MarkBootCompleted()
	app.Tasks.Prune(200)
	app.Schedules = NewScheduleService(app)
	logger.Printf("定时任务服务已加载（%d 个任务）", len(app.Schedules.List()))

	if ver, err := app.LV.Ping(); err != nil {
		logger.Printf("WARN libvirt 暂不可用 (%s): %v", cfg.LibvirtSocket, err)
		events.Add("libvirt.unavailable", "warning", "system", "", "无法连接 libvirt", err.Error())
	} else {
		logger.Printf("libvirt 已连接，版本 %s", ver)
	}
	if err := app.Net.EnsureDefaultBridge(); err != nil {
		logger.Printf("WARN 默认网桥 %s 初始化失败: %v", cfg.Bridge, err)
		events.Add("network.bridge.error", "error", "network", cfg.Bridge, "默认网桥初始化失败", err.Error())
	} else {
		logger.Printf("默认桥接网络 %s (%s) 就绪", cfg.Bridge, cfg.BridgeCIDR)
	}
	app.VMs.AutoStartVMs()
	monitor, err := NewMonitorService(app)
	if err != nil {
		return nil, err
	}
	app.Monitor = monitor
	logger.Printf("系统资源监控已启动（SQLite: %s，采样间隔 %s）", monitor.cfg.MonitorDBPath(), monitor.cfg.MonitorInterval)
	logger.Printf("加速模式: %s (accel=%s)", app.accelDescription(), app.accel())
	return app, nil
}

func readVersionFile(path string) string {
	if b, err := os.ReadFile(path); err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return v
		}
	}
	return model.Version
}

// kvmUsable verifies that /dev/kvm exists, answers KVM_GET_API_VERSION and can
// actually create a VM. The last check matters inside VMs without nested
// virtualization: the KVM module and /dev/kvm node exist, but KVM_CREATE_VM
// fails when VMX/SVM is unavailable (e.g. a QEMU TCG guest running the ISO).
func cpuHasVirtFlags() bool {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "flags") {
			for _, f := range strings.Fields(line) {
				if f == "vmx" || f == "svm" {
					return true
				}
			}
		}
	}
	return false
}

func kvmUsable() bool {
	if !cpuHasVirtFlags() {
		return false
	}
	fd, err := unix.Open("/dev/kvm", unix.O_RDWR|unix.O_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	const (
		kvmGetAPIVersion = 0xAE00
		kvmCreateVM      = 0xAE01
	)
	r, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), kvmGetAPIVersion, 0)
	if errno != 0 || r != 12 {
		return false
	}
	vmfd, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), kvmCreateVM, 0)
	if errno != 0 || int(vmfd) < 0 {
		return false
	}
	_ = unix.Close(int(vmfd))
	return true
}

// accel returns "kvm" or "qemu" (TCG) according to configuration and /dev/kvm.
func (a *App) accel() string {
	switch strings.ToLower(a.Cfg.AccelMode) {
	case "tcg", "qemu":
		return "qemu"
	case "kvm":
		return "kvm"
	default:
		if kvmUsable() {
			return "kvm"
		}
		return "qemu"
	}
}

func (a *App) Close() {
	if a != nil && a.Monitor != nil {
		a.Monitor.Close()
	}
	if a != nil && a.VNCShare != nil {
		a.VNCShare.Close()
	}
}

func (a *App) accelDescription() string {
	if a.accel() == "kvm" {
		return "KVM 硬件虚拟化"
	}
	return "QEMU TCG 软件模拟（未检测到可用的 /dev/kvm）"
}

// RunBackground periodically reconciles VM state with libvirt and self-heals managed bridges.
func (a *App) RunBackground(ctx context.Context) {
	if a.Monitor != nil {
		go a.Monitor.Run(ctx)
	}
	if a.Schedules != nil {
		go a.Schedules.Run(ctx)
	}
	interval := a.Cfg.StatusSyncEvery
	if interval <= 0 {
		interval = 2 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	ticks := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			a.VMs.SyncStates()
			ticks++
			if ticks%15 == 0 {
				if err := a.Net.EnsureDefaultBridge(); err != nil {
					a.Logger.Printf("WARN 自动恢复默认网桥失败: %v", err)
				}
				a.VNCShare.Reconcile()
			}
		}
	}
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if fi, e := d.Info(); e == nil {
			total += fi.Size()
		}
		return nil
	})
	return total
}

func (a *App) StorageUsage() *model.StorageUsage {
	var st syscall.Statfs_t
	u := &model.StorageUsage{Path: a.Cfg.DataDir}
	if err := syscall.Statfs(a.Cfg.DataDir, &st); err == nil {
		u.TotalBytes = st.Blocks * uint64(st.Bsize)
		u.AvailableBytes = st.Bavail * uint64(st.Bsize)
		u.UsedBytes = (st.Blocks - st.Bfree) * uint64(st.Bsize)
		if u.TotalBytes > 0 {
			u.UsagePercent = float64(u.UsedBytes) * 100 / float64(u.TotalBytes)
		}
	}
	u.ImagesBytes = dirSize(a.Cfg.ImageDir())
	u.DisksBytes = dirSize(a.Cfg.DiskDir())
	a.Images.mu.Lock()
	u.ImageCount = len(a.Images.images)
	a.Images.mu.Unlock()
	a.VMs.mu.Lock()
	u.VMCount = len(a.VMs.vms)
	for _, vm := range a.VMs.vms {
		if vm.State == model.StateRunning {
			u.RunningVMCount++
		}
	}
	a.VMs.mu.Unlock()
	return u
}

func (a *App) Health() *model.Health {
	now := time.Now()
	h := &model.Health{
		Status:        "ok",
		Version:       a.Version,
		Product:       model.ProductName,
		Stage:         model.StageName,
		Time:          now,
		UptimeSeconds: int64(now.Sub(a.StartTime).Seconds()),
		Accel:         a.accel(),
		KVM:           a.accel() == "kvm",
		Bridge:        a.Cfg.Bridge,
		DataDir:       a.Cfg.DataDir,
		Services:      []model.HealthService{},
	}
	h.Hostname, _ = os.Hostname()
	degraded := false
	if ver, err := a.LV.Ping(); err != nil {
		h.Services = append(h.Services, model.HealthService{Name: "libvirt", OK: false, Message: err.Error()})
		degraded = true
	} else {
		h.LibvirtVersion = ver
		h.Services = append(h.Services, model.HealthService{Name: "libvirt", OK: true, Message: "libvirt " + ver + " 连接正常"})
	}
	if h.KVM {
		h.Services = append(h.Services, model.HealthService{Name: "kvm", OK: true, Message: "KVM 硬件虚拟化可用"})
	} else {
		h.Services = append(h.Services, model.HealthService{Name: "kvm", OK: false, Message: "未检测到可用的 /dev/kvm，当前使用 QEMU TCG 软件模拟"})
		degraded = true
	}
	netStatus := a.Net.Status()
	bridgeOK := false
	bridgeMsg := "网桥 " + a.Cfg.Bridge + " 不存在"
	for _, br := range netStatus.Bridges {
		if br.Name == a.Cfg.Bridge {
			bridgeOK = strings.EqualFold(br.State, "up") || strings.EqualFold(br.State, "unknown")
			bridgeMsg = "网桥 " + br.Name + " 状态 " + br.State + "，地址 " + strings.Join(br.Addresses, ", ")
			break
		}
	}
	h.Services = append(h.Services, model.HealthService{Name: "network", OK: bridgeOK, Message: bridgeMsg})
	if !bridgeOK {
		degraded = true
	}
	storage := a.StorageUsage()
	h.Storage = storage
	storageOK := storage.TotalBytes > 0 && storage.UsagePercent < 95
	storageMsg := "存储使用率正常"
	if !storageOK {
		storageMsg = "存储空间不足或不可用"
		degraded = true
	}
	h.Services = append(h.Services, model.HealthService{Name: "storage", OK: storageOK, Message: storageMsg})
	if degraded {
		h.Status = "degraded"
	}
	return h
}
