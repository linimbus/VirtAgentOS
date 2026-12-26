// virtagentd is the VirtAgentOS management daemon.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"virtagentos/internal/api"
	"virtagentos/internal/config"
	"virtagentos/internal/model"
	"virtagentos/internal/service"
)

func main() {
	cfg := config.Load()
	listen := flag.String("listen", cfg.Listen, "HTTP listen address (env VIRTAGENT_LISTEN)")
	dataDir := flag.String("data-dir", cfg.DataDir, "persistent data directory (env VIRTAGENT_DATA_DIR)")
	libvirtSocket := flag.String("libvirt-socket", cfg.LibvirtSocket, "libvirt unix socket path")
	bridge := flag.String("bridge", cfg.Bridge, "default managed bridge name")
	bridgeCIDR := flag.String("bridge-cidr", cfg.BridgeCIDR, "default bridge gateway CIDR")
	accel := flag.String("accel", cfg.AccelMode, "acceleration mode: auto|kvm|tcg")
	vncListen := flag.String("vnc-listen", cfg.VNCListen, "VNC listen address for VMs")
	vncShareListen := flag.String("vnc-share-listen", cfg.VNCShareListen, "external VNC share listen address")
	vncTLSCert := flag.String("vnc-tls-cert", cfg.VNCTLSCert, "VNC share TLS certificate file (env VIRTAGENT_VNC_TLS_CERT)")
	vncTLSKey := flag.String("vnc-tls-key", cfg.VNCTLSKey, "VNC share TLS private key file (env VIRTAGENT_VNC_TLS_KEY)")
	updateRoot := flag.String("update-root", cfg.UpdateRoot, "filesystem root managed by online updates (env VIRTAGENT_UPDATE_ROOT)")
	updateSource := flag.String("update-source", cfg.UpdateSource, "default online update source URL (env VIRTAGENT_UPDATE_SOURCE)")
	updateScript := flag.String("update-script", cfg.UpdateScript, "online update shell script path")
	scriptsDir := flag.String("scripts-dir", cfg.ScriptsDir, "directory containing qemu-ifup/qemu-ifdown")
	flag.Parse()

	cfg.Listen = *listen
	cfg.DataDir = *dataDir
	cfg.LibvirtSocket = *libvirtSocket
	cfg.Bridge = *bridge
	cfg.BridgeCIDR = *bridgeCIDR
	cfg.AccelMode = *accel
	cfg.VNCListen = *vncListen
	cfg.VNCShareListen = *vncShareListen
	cfg.VNCTLSCert = strings.TrimSpace(*vncTLSCert)
	cfg.VNCTLSKey = strings.TrimSpace(*vncTLSKey)
	cfg.UpdateRoot = *updateRoot
	cfg.UpdateSource = strings.TrimSpace(*updateSource)
	cfg.UpdateScript = *updateScript
	cfg.ScriptsDir = *scriptsDir

	logger := log.New(os.Stdout, "[virtagentd] ", log.LstdFlags|log.Lmsgprefix)
	logger.Printf("%s %s 启动，数据目录 %s", "VirtAgentOS", model.Version, cfg.DataDir)
	app, err := service.NewApp(cfg, logger)
	if err != nil {
		logger.Fatalf("初始化失败: %v", err)
	}
	defer app.Close()
	server := api.New(app)
	httpSrv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go app.RunBackground(ctx)

	// Bind an explicit IPv4 socket for IPv4/empty listen hosts (default
	// 0.0.0.0:8080) so the daemon is reachable on all interfaces as 0.0.0.0.
	network := "tcp"
	if host, _, herr := net.SplitHostPort(cfg.Listen); herr == nil && !strings.Contains(host, ":") {
		network = "tcp4"
	}
	ln, err := net.Listen(network, cfg.Listen)
	if err != nil {
		logger.Fatalf("监听 %s 失败: %v", cfg.Listen, err)
	}
	errCh := make(chan error, 1)
	go func() {
		logger.Printf("管理 API 与 Web 控制台监听于 http://%s", ln.Addr().String())
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case sig := <-sigCh:
		logger.Printf("收到信号 %s，正在优雅关闭…", sig)
	case err := <-errCh:
		logger.Printf("HTTP 服务异常退出: %v", err)
	}
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	logger.Printf("已停止")
}
