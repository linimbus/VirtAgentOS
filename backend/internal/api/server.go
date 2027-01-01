package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/service"
	"virtagentos/internal/util"
	"virtagentos/internal/webui"
)

type ctxKey int

const userKey ctxKey = 1

type Server struct {
	app *service.App
	mux *http.ServeMux
}

func New(app *service.App) *Server {
	s := &Server{app: app, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.securityHeaders(s.mux)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) routes() {
	m := s.mux
	m.HandleFunc("GET /api/v1/health", s.handleHealth)
	m.HandleFunc("POST /api/v1/auth/login", s.handleLogin)
	m.HandleFunc("POST /api/v1/auth/logout", s.handleLogout)
	m.HandleFunc("GET /api/v1/auth/me", s.auth(s.handleMe))

	m.HandleFunc("GET /api/v1/system/info", s.auth(s.handleSystemInfo))
	m.HandleFunc("GET /api/v1/storage", s.auth(s.handleStorage))
	m.HandleFunc("GET /api/v1/monitor/snapshot", s.auth(s.handleMonitorSnapshot))
	m.HandleFunc("POST /api/v1/monitor/sample", s.auth(s.handleMonitorSample))
	m.HandleFunc("GET /api/v1/monitor/history", s.auth(s.handleMonitorHistory))
	m.HandleFunc("GET /api/v1/monitor/config-history", s.auth(s.handleMonitorConfigHistory))
	m.HandleFunc("GET /api/v1/monitor/cpu-policy", s.auth(s.handleMonitorCPUPolicyGet))
	m.HandleFunc("PUT /api/v1/monitor/cpu-policy", s.auth(s.handleMonitorCPUPolicyPut))
	m.HandleFunc("GET /api/v1/system/update", s.auth(s.handleSystemUpdateGet))
	m.HandleFunc("PUT /api/v1/system/update/config", s.auth(s.handleSystemUpdateConfigPut))
	m.HandleFunc("POST /api/v1/system/update/check", s.auth(s.handleSystemUpdateCheck))
	m.HandleFunc("POST /api/v1/system/update/apply", s.auth(s.handleSystemUpdateApply))
	m.HandleFunc("POST /api/v1/system/update/rollback", s.auth(s.handleSystemUpdateRollback))

	m.HandleFunc("GET /api/v1/vms", s.auth(s.handleVMList))
	m.HandleFunc("POST /api/v1/vms", s.auth(s.handleVMCreate))
	m.HandleFunc("GET /api/v1/vms/{id}", s.auth(s.handleVMGet))
	m.HandleFunc("PUT /api/v1/vms/{id}", s.auth(s.handleVMUpdate))
	m.HandleFunc("PATCH /api/v1/vms/{id}", s.auth(s.handleVMUpdate))
	m.HandleFunc("DELETE /api/v1/vms/{id}", s.auth(s.handleVMDelete))
	m.HandleFunc("POST /api/v1/vms/{id}/start", s.auth(s.handleVMStart))
	m.HandleFunc("POST /api/v1/vms/{id}/stop", s.auth(s.handleVMStop))
	m.HandleFunc("POST /api/v1/vms/{id}/force-stop", s.auth(s.handleVMForceStop))
	m.HandleFunc("POST /api/v1/vms/{id}/reboot", s.auth(s.handleVMReboot))
	m.HandleFunc("POST /api/v1/vms/{id}/restart", s.auth(s.handleVMReboot))
	m.HandleFunc("GET /api/v1/vms/{id}/console", s.auth(s.handleVMConsole))
	m.HandleFunc("GET /api/v1/vms/{id}/vnc", s.handleVMVNC)
	m.HandleFunc("GET /api/v1/vms/{id}/vnc-share", s.auth(s.handleVMVNCShareGet))
	m.HandleFunc("PUT /api/v1/vms/{id}/vnc-share", s.auth(s.handleVMVNCSharePut))
	m.HandleFunc("GET /api/v1/vms/{id}/screenshot", s.auth(s.handleVMScreenshot))
	m.HandleFunc("GET /api/v1/vms/{id}/log", s.auth(s.handleVMLog))
	m.HandleFunc("POST /api/v1/vms/{id}/eject-iso", s.auth(s.handleVMEjectISO))
	m.HandleFunc("POST /api/v1/vms/{id}/clone", s.auth(s.handleVMClone))
	m.HandleFunc("GET /api/v1/vms/{id}/snapshots", s.auth(s.handleVMSnapshotList))
	m.HandleFunc("POST /api/v1/vms/{id}/snapshots", s.auth(s.handleVMSnapshotCreate))
	m.HandleFunc("POST /api/v1/vms/{id}/snapshots/{name}/revert", s.auth(s.handleVMSnapshotRevert))
	m.HandleFunc("DELETE /api/v1/vms/{id}/snapshots/{name}", s.auth(s.handleVMSnapshotDelete))

	m.HandleFunc("GET /api/v1/files", s.auth(s.handleFileList))
	m.HandleFunc("GET /api/v1/files/usage", s.auth(s.handleFileUsage))
	m.HandleFunc("POST /api/v1/files/upload", s.auth(s.handleFileUpload))
	m.HandleFunc("GET /api/v1/files/download", s.auth(s.handleFileDownload))
	m.HandleFunc("POST /api/v1/files/mkdir", s.auth(s.handleFileMkdir))
	m.HandleFunc("POST /api/v1/files/rename", s.auth(s.handleFileRename))
	m.HandleFunc("DELETE /api/v1/files", s.auth(s.handleFileDelete))
	m.HandleFunc("GET /api/v1/isos", s.auth(s.handleISOList))

	m.HandleFunc("GET /api/v1/images", s.auth(s.handleImageList))
	m.HandleFunc("POST /api/v1/images/import", s.auth(s.handleImageImport))
	m.HandleFunc("GET /api/v1/images/{id}", s.auth(s.handleImageGet))
	m.HandleFunc("DELETE /api/v1/images/{id}", s.auth(s.handleImageDelete))
	m.HandleFunc("POST /api/v1/images/{id}/verify", s.auth(s.handleImageVerify))

	m.HandleFunc("GET /api/v1/networks", s.auth(s.handleNetworkList))
	m.HandleFunc("POST /api/v1/networks", s.auth(s.handleNetworkCreate))
	m.HandleFunc("DELETE /api/v1/networks/{name}", s.auth(s.handleNetworkDelete))

	m.HandleFunc("GET /api/v1/pci", s.auth(s.handlePCIList))

	m.HandleFunc("GET /api/v1/tasks", s.auth(s.handleTaskList))
	m.HandleFunc("GET /api/v1/tasks/{id}", s.auth(s.handleTaskGet))
	m.HandleFunc("POST /api/v1/tasks/{id}/cancel", s.auth(s.handleTaskCancel))

	m.HandleFunc("GET /api/v1/schedules", s.auth(s.handleScheduleList))
	m.HandleFunc("POST /api/v1/schedules", s.auth(s.handleScheduleCreate))
	m.HandleFunc("GET /api/v1/schedules/{id}", s.auth(s.handleScheduleGet))
	m.HandleFunc("PUT /api/v1/schedules/{id}", s.auth(s.handleScheduleUpdate))
	m.HandleFunc("DELETE /api/v1/schedules/{id}", s.auth(s.handleScheduleDelete))
	m.HandleFunc("PUT /api/v1/schedules/{id}/enabled", s.auth(s.handleScheduleEnabled))
	m.HandleFunc("POST /api/v1/schedules/{id}/run", s.auth(s.handleScheduleRun))
	m.HandleFunc("GET /api/v1/schedules/{id}/runs", s.auth(s.handleScheduleRuns))

	m.HandleFunc("GET /api/v1/events", s.auth(s.handleEvents))
	m.HandleFunc("GET /api/v1/audit", s.auth(s.handleAudit))

	m.HandleFunc("/", s.handleStatic)
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{"error": model.APIError{Code: code, Message: message}})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求 JSON 无效: %w", err)
	}
	return nil
}

func opError(w http.ResponseWriter, err error) {
	msg := err.Error()
	lower := strings.ToLower(msg)
	status, code := http.StatusBadRequest, "bad_request"
	switch {
	case strings.Contains(msg, "不存在"), strings.Contains(lower, "not found"), strings.Contains(lower, "no such"), errors.Is(err, os.ErrNotExist):
		status, code = http.StatusNotFound, "not_found"
	case strings.Contains(msg, "已存在"), strings.Contains(msg, "已在运行"), strings.Contains(msg, "未在运行"),
		strings.Contains(msg, "无法删除"), strings.Contains(msg, "不能删除"), strings.Contains(msg, "仍被"),
		strings.Contains(msg, "无法重启"):
		status, code = http.StatusConflict, "conflict"
	case strings.Contains(msg, "失败"), strings.Contains(lower, "libvirt"), strings.Contains(lower, "error"):
		status, code = http.StatusInternalServerError, "operation_failed"
	}
	writeErr(w, status, code, msg)
}

func currentUser(r *http.Request) *model.User {
	u, _ := r.Context().Value(userKey).(*model.User)
	return u
}

func actorOf(r *http.Request) string {
	if u := currentUser(r); u != nil {
		return u.Username
	}
	return "anonymous"
}

func (s *Server) authenticate(r *http.Request) (*model.User, error) {
	token := ""
	if h := r.Header.Get("Authorization"); len(h) > 7 && strings.EqualFold(h[:7], "bearer ") {
		token = strings.TrimSpace(h[7:])
	}
	if token == "" {
		if c, err := r.Cookie("va_session"); err == nil {
			token = c.Value
		}
	}
	if token == "" {
		return nil, errors.New("缺少认证令牌")
	}
	return s.app.Auth.VerifyToken(token)
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, err := s.authenticate(r)
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "未登录或登录已过期")
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	}
}

func (s *Server) auditOp(r *http.Request, action, resource, resourceID string, params any, opErr error) {
	s.app.Audit.Record(actorOf(r), action, resource, resourceID, params, opErr, r.RemoteAddr)
}

func (s *Server) submitTask(r *http.Request, typ, resourceType, resourceName, action string, params any, fn func(context.Context, *service.TaskHandle) (any, error)) *model.Task {
	actor := actorOf(r)
	remote := r.RemoteAddr
	return s.app.Tasks.Submit(typ, resourceType, resourceName, actor, params, func(ctx context.Context, h *service.TaskHandle) (any, error) {
		res, err := fn(ctx, h)
		s.app.Audit.Record(actor, action, resourceType, "", params, err, remote)
		return res, err
	})
}

func writeTaskAccepted(w http.ResponseWriter, t *model.Task) {
	w.Header().Set("Location", "/api/v1/tasks/"+t.ID)
	writeJSON(w, http.StatusAccepted, map[string]any{"taskId": t.ID, "task": t})
}

func queryLimit(r *http.Request, def int) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n <= 0 {
		return def
	}
	if n > 1000 {
		n = 1000
	}
	return n
}

func requestAuthority(r *http.Request) string {
	if h := r.URL.Query().Get("host"); h != "" {
		return h
	}
	if r.Host != "" {
		return r.Host
	}
	return "127.0.0.1:8080"
}

// ---------- auth ----------

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	u, err := s.app.Auth.Login(strings.TrimSpace(req.Username), req.Password)
	if err != nil {
		s.app.Audit.Record(strings.TrimSpace(req.Username), "auth.login", "user", req.Username, map[string]any{"username": req.Username}, err, r.RemoteAddr)
		writeErr(w, http.StatusUnauthorized, "unauthorized", err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: "va_session", Value: u.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		MaxAge: 86400, Expires: time.Now().Add(24 * time.Hour),
	})
	s.app.Audit.Record(u.Username, "auth.login", "user", u.Username, map[string]any{"username": u.Username}, nil, r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]any{"token": u.Token, "user": model.User{Username: u.Username, Role: u.Role}, "expiresAt": u.ExpiresAt})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{Name: "va_session", Value: "", Path: "/", HttpOnly: true, MaxAge: -1, Expires: time.Unix(0, 0)})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"user": currentUser(r)})
}

// ---------- system ----------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Health())
}

func (s *Server) handleSystemInfo(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"health": s.app.Health(),
		"settings": map[string]any{
			"bridge":               s.app.Cfg.Bridge,
			"bridgeCidr":           s.app.Cfg.BridgeCIDR,
			"libvirtSocket":        s.app.Cfg.LibvirtSocket,
			"dataDir":              s.app.Cfg.DataDir,
			"fileRoot":             s.app.Files.Root(),
			"accelMode":            s.app.Cfg.AccelMode,
			"vncListen":            s.app.Cfg.VNCListen,
			"vncShareListen":       s.app.Cfg.VNCShareListen,
			"statusSyncSecs":       int(s.app.Cfg.StatusSyncEvery.Seconds()),
			"version":              s.app.Version,
			"updateRoot":           s.app.Cfg.UpdateRootClean(),
			"updateScript":         s.app.Cfg.UpdateScript,
			"monitorEnabled":       s.app.Cfg.MonitorEnabled,
			"monitorIntervalSecs":  int(s.app.Cfg.MonitorInterval.Seconds()),
			"monitorRetentionDays": s.app.Cfg.MonitorRetentionDays,
			"monitorDatabase":      s.app.Cfg.MonitorDBPath(),
		},
	})
}

func (s *Server) monitorUnavailable(w http.ResponseWriter) bool {
	if s.app.Monitor == nil {
		writeErr(w, http.StatusServiceUnavailable, "monitor_unavailable", "系统资源监控服务未初始化")
		return true
	}
	return false
}

func (s *Server) handleMonitorSnapshot(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.app.Monitor.Snapshot())
}

func (s *Server) handleMonitorSample(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	snap, err := s.app.Monitor.SampleNow("manual")
	s.auditOp(r, "monitor.sample", "system", "monitor", map[string]any{"reason": "manual"}, err)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "monitor_sample_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleMonitorHistory(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	hist, err := s.app.Monitor.History(r.URL.Query().Get("window"), queryLimit(r, 240))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, hist)
}

func (s *Server) handleMonitorConfigHistory(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	snaps, err := s.app.Monitor.ConfigHistory(queryLimit(r, 20))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "monitor_config_history_failed", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func (s *Server) handleMonitorCPUPolicyGet(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	writeJSON(w, http.StatusOK, s.app.Monitor.CPUPolicy())
}

func (s *Server) handleMonitorCPUPolicyPut(w http.ResponseWriter, r *http.Request) {
	if s.monitorUnavailable(w) {
		return
	}
	var req model.CPUGovernorRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	policy, err := s.app.Monitor.SetCPUGovernor(req.Governor)
	s.auditOp(r, "monitor.cpu_policy", "system", "cpu", map[string]any{"governor": strings.TrimSpace(req.Governor)}, err)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrMonitorUnsupported), errors.Is(err, service.ErrMonitorInvalidGovernor):
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		default:
			writeErr(w, http.StatusInternalServerError, "cpu_policy_failed", err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, policy)
}

func (s *Server) handleStorage(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.StorageUsage())
}

func (s *Server) handlePCIList(w http.ResponseWriter, r *http.Request) {
	info, err := s.app.PCI.Info()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "pci_error", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// ---------- VMs ----------

func (s *Server) handleVMList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"vms": s.app.VMs.List()})
}

func (s *Server) handleVMGet(w http.ResponseWriter, r *http.Request) {
	vm, err := s.app.VMs.Get(r.PathValue("id"))
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMCreate(w http.ResponseWriter, r *http.Request) {
	var req model.CreateVMRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	task := s.submitTask(r, "vm.create", "vm", req.Name, "vm.create", req, func(ctx context.Context, h *service.TaskHandle) (any, error) {
		vm, err := s.app.VMs.Create(ctx, req, h)
		if err != nil {
			return nil, err
		}
		h.SetResource(vm.ID, vm.Name)
		return vm, nil
	})
	writeTaskAccepted(w, task)
}

func (s *Server) handleVMDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.app.VMs.Delete(id)
	s.auditOp(r, "vm.delete", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleVMStart(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vm, err := s.app.VMs.Start(id)
	s.auditOp(r, "vm.start", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vm, err := s.app.VMs.Stop(id)
	s.auditOp(r, "vm.stop", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMForceStop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vm, err := s.app.VMs.ForceStop(id)
	s.auditOp(r, "vm.force-stop", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMReboot(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vm, err := s.app.VMs.Reboot(id)
	s.auditOp(r, "vm.reboot", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMConsole(w http.ResponseWriter, r *http.Request) {
	info, err := s.app.VMs.Console(r.PathValue("id"), requestAuthority(r))
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleVMScreenshot(w http.ResponseWriter, r *http.Request) {
	data, mime, err := s.app.VMs.Screenshot(r.PathValue("id"))
	if err != nil {
		opError(w, err)
		return
	}
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) handleVMLog(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	tail, _ := strconv.ParseInt(r.URL.Query().Get("tail"), 10, 64)
	text, err := s.app.VMs.SerialLogTail(id, tail)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vm": id, "log": text})
}

func (s *Server) handleVMEjectISO(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	vm, err := s.app.VMs.EjectISO(id)
	s.auditOp(r, "vm.eject-iso", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req model.UpdateVMRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	vm, err := s.app.VMs.Update(id, req)
	s.auditOp(r, "vm.update", "vm", id, map[string]any{"vm": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMClone(w http.ResponseWriter, r *http.Request) {
	sourceID := r.PathValue("id")
	var req model.CloneVMRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	task := s.submitTask(r, "vm.clone", "vm", req.Name, "vm.clone", map[string]any{"source": sourceID, "name": req.Name, "description": req.Description}, func(ctx context.Context, h *service.TaskHandle) (any, error) {
		vm, err := s.app.VMs.Clone(ctx, sourceID, req, h)
		if err != nil {
			return nil, err
		}
		h.SetResource(vm.ID, vm.Name)
		return vm, nil
	})
	writeTaskAccepted(w, task)
}

func (s *Server) handleVMSnapshotList(w http.ResponseWriter, r *http.Request) {
	snaps, err := s.app.VMs.ListSnapshots(r.PathValue("id"))
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func (s *Server) handleVMSnapshotCreate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req model.CreateSnapshotRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	sn, err := s.app.VMs.CreateSnapshot(id, req)
	s.auditOp(r, "vm.snapshot.create", "vm", id, map[string]any{"vm": id, "name": req.Name}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sn)
}

func (s *Server) handleVMSnapshotRevert(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.PathValue("name")
	vm, err := s.app.VMs.RevertSnapshot(id, name)
	s.auditOp(r, "vm.snapshot.revert", "vm", id, map[string]any{"vm": id, "name": name}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

func (s *Server) handleVMSnapshotDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	name := r.PathValue("name")
	vm, err := s.app.VMs.DeleteSnapshot(id, name)
	s.auditOp(r, "vm.snapshot.delete", "vm", id, map[string]any{"vm": id, "name": name}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vm)
}

// ---------- managed file browser (/data only) ----------

func writeFileError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrInvalidFilePath):
		writeErr(w, http.StatusBadRequest, "invalid_path", err.Error())
	case errors.Is(err, service.ErrForbiddenFilePath):
		writeErr(w, http.StatusForbidden, "forbidden_path", err.Error())
	case errors.Is(err, fs.ErrNotExist):
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, os.ErrPermission):
		writeErr(w, http.StatusForbidden, "permission_denied", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "io_error", err.Error())
	}
}

func (s *Server) handleFileList(w http.ResponseWriter, r *http.Request) {
	listing, err := s.app.Files.List(r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) handleFileUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.app.Files.DiskUsage(r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

func (s *Server) handleFileMkdir(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	entry, err := s.app.Files.Mkdir(req.Path)
	s.auditOp(r, "file.mkdir", "file", req.Path, map[string]any{"path": req.Path}, err)
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, entry)
}

func (s *Server) handleFileRename(w http.ResponseWriter, r *http.Request) {
	var req struct {
		From string `json:"from"`
		To   string `json:"to"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	entry, err := s.app.Files.Rename(req.From, req.To)
	s.auditOp(r, "file.rename", "file", req.From, map[string]any{"from": req.From, "to": req.To}, err)
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (s *Server) handleFileDelete(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	err := s.app.Files.Delete(p)
	s.auditOp(r, "file.delete", "file", p, map[string]any{"path": p}, err)
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "path": p})
}

func (s *Server) handleFileUpload(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if !strings.HasPrefix(strings.ToLower(ct), "multipart/") {
		writeErr(w, http.StatusBadRequest, "bad_request", "上传接口需要 multipart/form-data")
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "解析上传请求失败: "+err.Error())
		return
	}
	dirRel := r.URL.Query().Get("path")
	uploaded := []model.FileEntry{}
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传内容失败: "+perr.Error())
			return
		}
		switch part.FormName() {
		case "path":
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			_ = part.Close()
			dirRel = strings.TrimSpace(string(b))
		case "file":
			filename := part.FileName()
			if filename == "" {
				_ = part.Close()
				continue
			}
			entry, serr := s.app.Files.SaveFile(dirRel, filename, part)
			_ = part.Close()
			if serr != nil {
				s.auditOp(r, "file.upload", "file", filename, map[string]any{"path": dirRel, "filename": filename}, serr)
				writeFileError(w, serr)
				return
			}
			uploaded = append(uploaded, *entry)
		default:
			_ = part.Close()
		}
	}
	if len(uploaded) == 0 {
		writeErr(w, http.StatusBadRequest, "bad_request", "上传请求缺少 file 字段")
		return
	}
	for _, e := range uploaded {
		s.auditOp(r, "file.upload", "file", e.Path, map[string]any{"path": e.Path, "size": e.Size}, nil)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"uploaded": uploaded, "count": len(uploaded), "path": dirRel})
}

func (s *Server) handleFileDownload(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	f, fi, name, clean, err := s.app.Files.OpenForDownload(p)
	if err != nil {
		writeFileError(w, err)
		return
	}
	defer f.Close()
	ctype := mime.TypeByExtension(filepath.Ext(name))
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	if cd := mime.FormatMediaType("attachment", map[string]string{"filename": name}); cd != "" {
		w.Header().Set("Content-Disposition", cd)
	} else {
		w.Header().Set("Content-Disposition", "attachment")
	}
	s.auditOp(r, "file.download", "file", clean, map[string]any{"path": clean}, nil)
	http.ServeContent(w, r, name, fi.ModTime(), f)
}

func (s *Server) handleISOList(w http.ResponseWriter, r *http.Request) {
	isos, err := s.app.Files.ISOs()
	if err != nil {
		writeFileError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"root": s.app.Files.Root(), "isos": isos})
}

// ---------- images ----------

func (s *Server) handleImageList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"images": s.app.Images.List()})
}

func (s *Server) handleImageGet(w http.ResponseWriter, r *http.Request) {
	img, err := s.app.Images.Resolve(r.PathValue("id"))
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, img)
}

func (s *Server) handleImageDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.app.Images.Delete(id)
	s.auditOp(r, "image.delete", "image", id, map[string]any{"image": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleImageVerify(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	res, err := s.app.Images.Verify(id)
	s.auditOp(r, "image.verify", "image", id, map[string]any{"image": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleImageImport(w http.ResponseWriter, r *http.Request) {
	ct := r.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "multipart/") {
		s.importMultipart(w, r)
		return
	}
	var req struct {
		SourcePath  string `json:"sourcePath"`
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if strings.TrimSpace(req.SourcePath) == "" {
		writeErr(w, http.StatusBadRequest, "bad_request", "sourcePath 不能为空")
		return
	}
	src := req.SourcePath
	task := s.submitTask(r, "image.import", "image", req.Name, "image.import", map[string]any{"sourcePath": src, "name": req.Name}, func(ctx context.Context, h *service.TaskHandle) (any, error) {
		img, err := s.app.Images.Import(ctx, src, req.Name, req.Description, true, h)
		if err != nil {
			return nil, err
		}
		h.SetResource(img.ID, img.Name)
		return img, nil
	})
	writeTaskAccepted(w, task)
}

func (s *Server) importMultipart(w http.ResponseWriter, r *http.Request) {
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "解析上传请求失败: "+err.Error())
		return
	}
	tmp := filepath.Join(s.app.Cfg.TempDir(), "upload-"+util.NewUUID())
	name, desc, filename := "", "", ""
	saved := false
	cleanup := func() { _ = os.Remove(tmp) }
	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if perr != nil {
			cleanup()
			writeErr(w, http.StatusBadRequest, "bad_request", "读取上传内容失败: "+perr.Error())
			return
		}
		switch part.FormName() {
		case "file":
			filename = part.FileName()
			f, ferr := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
			if ferr != nil {
				_ = part.Close()
				cleanup()
				writeErr(w, http.StatusInternalServerError, "io_error", "创建临时文件失败: "+ferr.Error())
				return
			}
			_, cerr := io.Copy(f, part)
			cerr2 := f.Close()
			_ = part.Close()
			if cerr != nil || cerr2 != nil {
				cleanup()
				writeErr(w, http.StatusInternalServerError, "io_error", "保存上传文件失败")
				return
			}
			saved = true
		case "name":
			b, _ := io.ReadAll(io.LimitReader(part, 512))
			name = strings.TrimSpace(string(b))
			_ = part.Close()
		case "description":
			b, _ := io.ReadAll(io.LimitReader(part, 4096))
			desc = strings.TrimSpace(string(b))
			_ = part.Close()
		default:
			_ = part.Close()
		}
	}
	if !saved {
		cleanup()
		writeErr(w, http.StatusBadRequest, "bad_request", "上传请求缺少 file 字段")
		return
	}
	if name == "" && filename != "" {
		name = strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename))
	}
	task := s.submitTask(r, "image.import", "image", name, "image.import", map[string]any{"filename": filename, "name": name, "description": desc}, func(ctx context.Context, h *service.TaskHandle) (any, error) {
		img, err := s.app.Images.Import(ctx, tmp, name, desc, false, h)
		if err != nil {
			_ = os.Remove(tmp)
			return nil, err
		}
		h.SetResource(img.ID, img.Name)
		return img, nil
	})
	writeTaskAccepted(w, task)
}

// ---------- networks ----------

func (s *Server) handleNetworkList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Net.Status())
}

func (s *Server) handleNetworkCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
		CIDR string `json:"cidr"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	err := s.app.Net.EnsureBridge(strings.TrimSpace(req.Name), strings.TrimSpace(req.CIDR))
	s.auditOp(r, "network.create", "network", req.Name, req, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.app.Net.Status())
}

func (s *Server) handleNetworkDelete(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	err := s.app.Net.DeleteBridge(name)
	s.auditOp(r, "network.delete", "network", name, map[string]any{"name": name}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "name": name})
}

// ---------- tasks / events / audit ----------

func (s *Server) handleTaskList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"tasks": s.app.Tasks.List(queryLimit(r, 100))})
}

func (s *Server) handleTaskGet(w http.ResponseWriter, r *http.Request) {
	t := s.app.Tasks.Get(r.PathValue("id"))
	if t == nil {
		writeErr(w, http.StatusNotFound, "not_found", "任务不存在")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleTaskCancel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	t := s.app.Tasks.Get(id)
	if t == nil {
		writeErr(w, http.StatusNotFound, "not_found", "任务不存在")
		return
	}
	err := s.app.Tasks.Cancel(id)
	s.auditOp(r, "task.cancel", "task", id, map[string]any{"task": id}, err)
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "taskId": id})
}

func (s *Server) writeScheduleError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrScheduleNotFound):
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, service.ErrScheduleInvalid):
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, service.ErrScheduleBusy):
		writeErr(w, http.StatusConflict, "conflict", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "schedule_failed", err.Error())
	}
}

func scheduleAuditParams(t *model.ScheduledTask) map[string]any {
	return map[string]any{
		"name":           t.Name,
		"scheduleType":   t.ScheduleType,
		"timeOfDay":      t.TimeOfDay,
		"weekday":        t.Weekday,
		"timeoutSeconds": t.TimeoutSeconds,
		"enabled":        t.Enabled,
		"scriptBytes":    len(t.Script),
	}
}

func (s *Server) handleScheduleList(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"schedules":  s.app.Schedules.List(),
		"serverTime": time.Now().UTC(),
	})
}

func (s *Server) handleScheduleGet(w http.ResponseWriter, r *http.Request) {
	t, err := s.app.Schedules.Get(r.PathValue("id"))
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleScheduleCreate(w http.ResponseWriter, r *http.Request) {
	var req model.ScheduledTaskRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	t, err := s.app.Schedules.Create(req, actorOf(r))
	params := map[string]any{"name": req.Name, "scheduleType": req.ScheduleType, "timeOfDay": req.TimeOfDay, "weekday": req.Weekday, "enabled": req.Enabled, "scriptBytes": len(req.Script)}
	s.auditOp(r, "schedule.create", "schedule", func() string {
		if t != nil {
			return t.ID
		}
		return ""
	}(), params, err)
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, t)
}

func (s *Server) handleScheduleUpdate(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req model.ScheduledTaskRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	t, err := s.app.Schedules.Update(id, req)
	params := map[string]any{"name": req.Name, "scheduleType": req.ScheduleType, "timeOfDay": req.TimeOfDay, "weekday": req.Weekday, "enabled": req.Enabled, "scriptBytes": len(req.Script)}
	s.auditOp(r, "schedule.update", "schedule", id, params, err)
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleScheduleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	err := s.app.Schedules.Delete(id)
	s.auditOp(r, "schedule.delete", "schedule", id, map[string]any{"scheduleId": id}, err)
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})
}

func (s *Server) handleScheduleEnabled(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req model.ScheduleEnabledRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	t, err := s.app.Schedules.SetEnabled(id, req.Enabled)
	action := "schedule.disable"
	if req.Enabled {
		action = "schedule.enable"
	}
	s.auditOp(r, action, "schedule", id, map[string]any{"enabled": req.Enabled}, err)
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

func (s *Server) handleScheduleRun(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	task, err := s.app.Schedules.Trigger(id, "manual", actorOf(r))
	s.auditOp(r, "schedule.run", "schedule", id, map[string]any{"scheduleId": id}, err)
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeTaskAccepted(w, task)
}

func (s *Server) handleScheduleRuns(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	runs, err := s.app.Schedules.Runs(id, queryLimit(r, 20))
	if err != nil {
		s.writeScheduleError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"scheduleId": id, "runs": runs})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"events": s.app.Events.List(queryLimit(r, 100))})
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"audit": s.app.Audit.List(queryLimit(r, 100))})
}

// ---------- static web UI ----------

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(r.URL.Path, "/")
	if strings.HasPrefix(p, "api/") {
		writeErr(w, http.StatusNotFound, "not_found", "API 路径不存在")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed", "不支持的请求方法")
		return
	}
	if p == "" {
		p = "index.html"
	}
	b, err := webui.Dist.ReadFile("dist/" + p)
	if err != nil {
		if p == "favicon.ico" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		b, err = webui.Dist.ReadFile("dist/index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		p = "index.html"
	}
	switch {
	case strings.HasSuffix(p, ".html"):
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	case strings.HasSuffix(p, ".js"):
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	case strings.HasSuffix(p, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(p, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(p, ".png"):
		w.Header().Set("Content-Type", "image/png")
	case strings.HasSuffix(p, ".ico"):
		w.Header().Set("Content-Type", "image/x-icon")
	}
	w.Header().Set("Cache-Control", "no-cache")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(b)
}
