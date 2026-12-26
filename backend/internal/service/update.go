package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtagentos/internal/model"
)

var (
	// ErrUpdateInvalid means the update request/configuration is invalid (HTTP 400).
	ErrUpdateInvalid = errors.New("更新请求无效")
	// ErrUpdateBusy means another update/rollback operation is running (HTTP 409).
	ErrUpdateBusy = errors.New("更新任务正在进行")
	// ErrUpdateNotFound means the requested version is not available (HTTP 404).
	ErrUpdateNotFound = errors.New("更新版本不存在")
	// ErrUpdateConflict means the requested version is already installed (HTTP 409).
	ErrUpdateConflict = errors.New("更新版本冲突")
)

var (
	updateVersionRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,39}$`)
	updateSHARe      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	updateProgressRe = regexp.MustCompile(`^\[(\d+)%\]\s*(.+)$`)
)

// RollbackPlan describes how a rollback will be applied.
type RollbackPlan struct {
	Mode      string // package | backup
	Version   string
	BackupDir string
}

// UpdateService manages the update source configuration, version discovery and
// execution of the virtagent-update shell script.
type UpdateService struct {
	app *App

	mu         sync.Mutex
	running    bool
	config     model.UpdateConfig
	index      *model.UpdateIndex
	indexErr   string
	indexAt    time.Time
	runningVer string
	httpClient *http.Client
}

func NewUpdateService(app *App) *UpdateService {
	s := &UpdateService{
		app:        app,
		httpClient: &http.Client{Timeout: 10 * time.Second},
		config: model.UpdateConfig{
			SourceURL:  normalizeSourceURLBestEffort(app.Cfg.UpdateSource),
			AutoReboot: true,
		},
		runningVer: app.Version,
	}
	if b, err := os.ReadFile(app.Cfg.UpdateConfigFile()); err == nil {
		var cfg model.UpdateConfig
		if json.Unmarshal(b, &cfg) == nil {
			cfg.SourceURL = normalizeSourceURLBestEffort(cfg.SourceURL)
			s.config = cfg
		}
	}
	return s
}

func normalizeSourceURLBestEffort(raw string) string {
	u, err := normalizeUpdateSource(raw)
	if err != nil {
		return strings.TrimSpace(raw)
	}
	return u
}

func normalizeUpdateSource(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("%w: 更新源地址必须为有效的 http:// 或 https:// URL", ErrUpdateInvalid)
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: 更新源地址不能包含查询参数或片段", ErrUpdateInvalid)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/"
	return u.String(), nil
}

func (s *UpdateService) readInstalledVersion() string {
	b, err := os.ReadFile(s.app.Cfg.VersionFile())
	if err == nil {
		if v := strings.TrimSpace(string(b)); v != "" {
			return v
		}
	}
	return s.runningVer
}

func (s *UpdateService) readState() model.UpdateState {
	var st model.UpdateState
	b, err := os.ReadFile(s.app.Cfg.UpdateStateFile())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(b, &st)
	if st.History == nil {
		st.History = []model.UpdateOperation{}
	}
	return st
}

func (s *UpdateService) writeState(st model.UpdateState) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicWritePath(s.app.Cfg.UpdateStateFile(), append(b, '\n'), 0o644)
}

func atomicWritePath(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := fmt.Sprintf("%s.tmp-%d-%d", path, os.Getpid(), time.Now().UnixNano())
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	_ = os.Chmod(tmp, perm)
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// MarkBootCompleted clears the reboot-pending flag when the service starts with
// the newly installed version, i.e. after the reboot completed the update.
func (s *UpdateService) MarkBootCompleted() {
	st := s.readState()
	cur := st.Current
	if cur == nil || cur.Status != "success" || !cur.RebootRequired || cur.BootCompleted {
		return
	}
	if s.runningVer != cur.ToVersion {
		return
	}
	if s.readInstalledVersion() != cur.ToVersion {
		return
	}
	cur.BootCompleted = true
	cur.RebootRequired = false
	cur.Message = fmt.Sprintf("已重启并运行版本 %s", cur.ToVersion)
	for i := range st.History {
		if st.History[i].ID == cur.ID {
			st.History[i].BootCompleted = true
			st.History[i].RebootRequired = false
			st.History[i].Message = cur.Message
			break
		}
	}
	if err := s.writeState(st); err == nil && s.app.Events != nil {
		s.app.Events.Add("system.update.boot_completed", "info", "system", "update",
			fmt.Sprintf("系统已重启并运行版本 %s", cur.ToVersion), "")
	}
}

func parseVersionNumbers(v string) []int {
	parts := regexp.MustCompile(`\d+`).FindAllString(v, -1)
	nums := make([]int, 0, 4)
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		nums = append(nums, n)
	}
	for len(nums) < 4 {
		nums = append(nums, 0)
	}
	return nums[:4]
}

func compareVersions(a, b string) int {
	na, nb := parseVersionNumbers(a), parseVersionNumbers(b)
	for i := 0; i < 4 && i < len(na) && i < len(nb); i++ {
		if na[i] < nb[i] {
			return -1
		}
		if na[i] > nb[i] {
			return 1
		}
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func normalizeUpdateIndex(idx *model.UpdateIndex) error {
	if idx == nil {
		return errors.New("更新源返回空索引")
	}
	if idx.Product != "" && idx.Product != model.ProductName {
		return fmt.Errorf("更新源产品不匹配: %s", idx.Product)
	}
	if idx.FormatVersion != 0 && idx.FormatVersion != 1 {
		return fmt.Errorf("不支持的更新索引格式版本: %d", idx.FormatVersion)
	}
	if len(idx.Versions) == 0 {
		return errors.New("更新源索引不包含任何版本")
	}
	seen := map[string]bool{}
	clean := make([]model.UpdatePackage, 0, len(idx.Versions))
	for _, v := range idx.Versions {
		v.Version = strings.TrimSpace(v.Version)
		v.File = strings.TrimSpace(v.File)
		v.SHA256 = strings.ToLower(strings.TrimSpace(v.SHA256))
		if !updateVersionRe.MatchString(v.Version) {
			return fmt.Errorf("更新索引包含无效版本号: %q", v.Version)
		}
		if seen[v.Version] {
			return fmt.Errorf("更新索引包含重复版本: %s", v.Version)
		}
		seen[v.Version] = true
		if v.File == "" || strings.ContainsAny(v.File, `/\`) || strings.Contains(v.File, "..") || !strings.HasSuffix(strings.ToLower(v.File), ".zip") {
			return fmt.Errorf("版本 %s 的更新包文件名无效: %q", v.Version, v.File)
		}
		if !updateSHARe.MatchString(v.SHA256) {
			return fmt.Errorf("版本 %s 缺少有效的 sha256 校验和", v.Version)
		}
		if v.Size < 0 {
			v.Size = 0
		}
		clean = append(clean, v)
	}
	sort.SliceStable(clean, func(i, j int) bool { return compareVersions(clean[i].Version, clean[j].Version) > 0 })
	idx.FormatVersion = 1
	idx.Product = model.ProductName
	idx.Versions = clean
	idx.Latest = clean[0].Version
	return nil
}

func (s *UpdateService) fetchIndex(source string) (*model.UpdateIndex, error) {
	base := strings.TrimRight(strings.TrimSpace(source), "/")
	if base == "" {
		return nil, fmt.Errorf("%w: 尚未配置更新源地址", ErrUpdateInvalid)
	}
	idxURL := base + "/index.json"
	req, err := http.NewRequest(http.MethodGet, idxURL, nil)
	if err != nil {
		return nil, fmt.Errorf("更新源地址无效: %w", err)
	}
	req.Header.Set("User-Agent", "virtagentd/update-check")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法访问更新源 %s: %v", idxURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("更新源返回 HTTP %d: %s", resp.StatusCode, idxURL)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, fmt.Errorf("读取更新源索引失败: %w", err)
	}
	var idx model.UpdateIndex
	if err := json.Unmarshal(body, &idx); err != nil {
		return nil, fmt.Errorf("更新源索引 JSON 无效: %w", err)
	}
	if err := normalizeUpdateIndex(&idx); err != nil {
		return nil, err
	}
	return &idx, nil
}

// CheckSource fetches and validates <source>/index.json. Cached results are
// reused for a short period unless force is true.
func (s *UpdateService) CheckSource(force bool) (*model.UpdateIndex, error) {
	s.mu.Lock()
	source := s.config.SourceURL
	if !force && s.index != nil && time.Since(s.indexAt) < 10*time.Second {
		idx := s.index
		s.mu.Unlock()
		return idx, nil
	}
	s.mu.Unlock()

	idx, err := s.fetchIndex(source)
	now := time.Now()
	s.mu.Lock()
	s.indexAt = now
	if err != nil {
		s.index = nil
		s.indexErr = err.Error()
	} else {
		s.index = idx
		s.indexErr = ""
	}
	s.mu.Unlock()
	return idx, err
}

func (s *UpdateService) listBackups() []model.UpdateBackup {
	dir := s.app.Cfg.UpdateBackupsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []model.UpdateBackup{}
	}
	out := []model.UpdateBackup{}
	for _, en := range entries {
		if !en.IsDir() {
			continue
		}
		metaPath := filepath.Join(dir, en.Name(), "meta.json")
		b, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var bk model.UpdateBackup
		if json.Unmarshal(b, &bk) != nil {
			continue
		}
		if bk.ID == "" {
			bk.ID = en.Name()
		}
		bk.Path = en.Name()
		out = append(out, bk)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (s *UpdateService) findBackupForVersion(version string) *model.UpdateBackup {
	backups := s.listBackups()
	for i := range backups {
		if backups[i].FromVersion == version {
			b := backups[i]
			return &b
		}
	}
	return nil
}

func (s *UpdateService) Status() *model.UpdateStatus {
	s.mu.Lock()
	cfg := s.config
	busy := s.running
	idx := s.index
	idxErr := s.indexErr
	idxAt := s.indexAt
	s.mu.Unlock()

	st := s.readState()
	runningVer := s.runningVer
	installedVer := s.readInstalledVersion()
	out := &model.UpdateStatus{
		RunningVersion:   runningVer,
		InstalledVersion: installedVer,
		SourceURL:        cfg.SourceURL,
		AutoReboot:       cfg.AutoReboot,
		Busy:             busy,
		UpdateRoot:       s.app.Cfg.UpdateRootClean(),
		LastOperation:    st.Current,
		History:          st.History,
		Backups:          s.listBackups(),
		Available:        []model.UpdatePackage{},
	}
	if out.History == nil {
		out.History = []model.UpdateOperation{}
	}
	if st.Current != nil && st.Current.Status == "success" && st.Current.RebootRequired && !st.Current.BootCompleted {
		out.RebootRequired = true
	}
	if idxErr != "" {
		out.IndexError = idxErr
	}
	if !idxAt.IsZero() {
		t := idxAt
		out.IndexCheckedAt = &t
	}
	if idx != nil {
		out.Latest = idx.Latest
		for _, p := range idx.Versions {
			p.Current = p.Version == runningVer
			p.Installed = p.Version == installedVer
			out.Available = append(out.Available, p)
		}
	}
	return out
}

// SaveConfig validates and persists the update source configuration.
func (s *UpdateService) SaveConfig(req model.UpdateConfigRequest) (model.UpdateConfig, error) {
	src, err := normalizeUpdateSource(req.SourceURL)
	if err != nil {
		return model.UpdateConfig{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	newCfg := s.config
	if req.AutoReboot != nil {
		newCfg.AutoReboot = *req.AutoReboot
	}
	changed := newCfg.SourceURL != src
	newCfg.SourceURL = src
	b, err := json.MarshalIndent(newCfg, "", "  ")
	if err != nil {
		return model.UpdateConfig{}, err
	}
	if err := atomicWritePath(s.app.Cfg.UpdateConfigFile(), append(b, '\n'), 0o644); err != nil {
		return model.UpdateConfig{}, fmt.Errorf("保存更新配置失败: %w", err)
	}
	s.config = newCfg
	if changed {
		s.index = nil
		s.indexErr = ""
		s.indexAt = time.Time{}
	}
	return newCfg, nil
}

// Reserve marks the update service busy for one operation.
func (s *UpdateService) Reserve() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return ErrUpdateBusy
	}
	s.running = true
	return nil
}

// Release clears the busy flag.
func (s *UpdateService) Release() {
	s.mu.Lock()
	s.running = false
	s.mu.Unlock()
}

// Busy reports whether an update or rollback operation is running.
func (s *UpdateService) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// ResolveApplyVersion validates a requested version (or "latest") against the
// configured source and returns the concrete version to install.
func (s *UpdateService) ResolveApplyVersion(reqVersion string) (string, error) {
	s.mu.Lock()
	source := s.config.SourceURL
	s.mu.Unlock()
	if source == "" {
		return "", fmt.Errorf("%w: 请先配置在线更新源地址", ErrUpdateInvalid)
	}
	idx, err := s.CheckSource(false)
	if err != nil {
		return "", fmt.Errorf("获取更新源索引失败: %w", err)
	}
	version := strings.TrimSpace(reqVersion)
	if version == "" || strings.EqualFold(version, "latest") {
		version = idx.Latest
	}
	if !updateVersionRe.MatchString(version) {
		return "", fmt.Errorf("%w: 版本号无效: %q", ErrUpdateInvalid, reqVersion)
	}
	found := false
	for _, p := range idx.Versions {
		if p.Version == version {
			found = true
			break
		}
	}
	if !found {
		return "", fmt.Errorf("%w: 更新源中不存在版本 %s", ErrUpdateNotFound, version)
	}
	if version == s.readInstalledVersion() {
		return "", fmt.Errorf("%w: 当前已安装版本 %s", ErrUpdateConflict, version)
	}
	return version, nil
}

// PlanRollback decides whether to roll back from a local backup or by applying
// the target version package from the source.
func (s *UpdateService) PlanRollback(req model.UpdateRollbackRequest) (*RollbackPlan, error) {
	version := strings.TrimSpace(req.Version)
	if version == "" {
		return nil, fmt.Errorf("%w: 缺少要回退到的版本号", ErrUpdateInvalid)
	}
	if !updateVersionRe.MatchString(version) {
		return nil, fmt.Errorf("%w: 版本号无效: %q", ErrUpdateInvalid, req.Version)
	}
	installed := s.readInstalledVersion()
	if version == installed {
		return nil, fmt.Errorf("%w: 当前已安装版本 %s，无需回退", ErrUpdateConflict, version)
	}
	if req.LocalBackup {
		bk := s.findBackupForVersion(version)
		if bk == nil {
			return nil, fmt.Errorf("%w: 本地备份中不存在版本 %s", ErrUpdateNotFound, version)
		}
		return &RollbackPlan{
			Mode:      "backup",
			Version:   version,
			BackupDir: filepath.Join(s.app.Cfg.UpdateBackupsDir(), bk.ID),
		}, nil
	}
	s.mu.Lock()
	source := s.config.SourceURL
	s.mu.Unlock()
	var indexErr error
	if source != "" {
		idx, err := s.CheckSource(false)
		if err != nil {
			indexErr = err
		} else {
			for _, p := range idx.Versions {
				if p.Version == version {
					return &RollbackPlan{Mode: "package", Version: version}, nil
				}
			}
		}
	}
	if bk := s.findBackupForVersion(version); bk != nil {
		return &RollbackPlan{
			Mode:      "backup",
			Version:   version,
			BackupDir: filepath.Join(s.app.Cfg.UpdateBackupsDir(), bk.ID),
		}, nil
	}
	if indexErr != nil {
		return nil, fmt.Errorf("%w: 版本 %s 不在更新源中，本地也无可用备份（更新源检查失败: %v）", ErrUpdateNotFound, version, indexErr)
	}
	return nil, fmt.Errorf("%w: 版本 %s 在更新源和本地备份中均不存在", ErrUpdateNotFound, version)
}

func (s *UpdateService) runUpdateScript(args []string, h *TaskHandle) (*model.UpdateOperation, error) {
	cfg := s.app.Cfg
	script := strings.TrimSpace(cfg.UpdateScript)
	if script == "" {
		return nil, errors.New("未配置更新脚本路径")
	}
	if fi, err := os.Stat(script); err != nil || fi.IsDir() {
		return nil, fmt.Errorf("更新脚本不可用: %s", script)
	}
	// Deliberately not using exec.CommandContext: killing the script mid-apply
	// could leave the system in a partial state. Update tasks cannot be cancelled.
	cmd := exec.Command(script, args...)
	cmd.Env = append(os.Environ(), "VIRTAGENT_DATA_DIR="+cfg.DataDir)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("启动更新脚本失败: %w", err)
	}
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || h == nil {
			continue
		}
		if m := updateProgressRe.FindStringSubmatch(line); m != nil {
			pct, _ := strconv.Atoi(m[1])
			h.Update(pct, strings.TrimSpace(m[2]))
		}
	}
	waitErr := cmd.Wait()
	st := s.readState()
	op := st.Current
	if waitErr != nil {
		msg := ""
		if op != nil {
			msg = strings.TrimSpace(op.Error)
			if msg == "" {
				msg = strings.TrimSpace(op.Message)
			}
		}
		if msg == "" {
			msg = strings.TrimSpace(stderr.String())
		}
		if msg == "" {
			msg = waitErr.Error()
		}
		return op, errors.New(msg)
	}
	if op == nil {
		return nil, errors.New("更新脚本已退出但未写入状态文件")
	}
	if op.Status != "success" {
		msg := strings.TrimSpace(op.Error)
		if msg == "" {
			msg = strings.TrimSpace(op.Message)
		}
		if msg == "" {
			msg = "更新脚本返回失败状态"
		}
		return op, errors.New(msg)
	}
	return op, nil
}

func (s *UpdateService) scriptCommonArgs() []string {
	cfg := s.app.Cfg
	args := []string{"--data-dir", cfg.DataDir, "--root", cfg.UpdateRootClean()}
	s.mu.Lock()
	auto := s.config.AutoReboot
	s.mu.Unlock()
	if !auto {
		args = append(args, "--no-reboot")
	}
	return args
}

func (s *UpdateService) emitUpdateEvent(op *model.UpdateOperation, err error) {
	if s.app.Events == nil {
		return
	}
	label := "更新"
	if op != nil && op.Action == "rollback" {
		label = "回退"
	}
	target := ""
	if op != nil {
		target = op.ToVersion
	}
	if err != nil {
		s.app.Events.Add("system.update.failed", "error", "system", "update",
			fmt.Sprintf("系统%s失败%s", label, versionSuffix(target)), err.Error())
		return
	}
	msg := ""
	if op != nil {
		msg = op.Message
	}
	s.app.Events.Add("system.update.succeeded", "info", "system", "update",
		fmt.Sprintf("系统%s成功%s", label, versionSuffix(target)), msg)
}

func versionSuffix(v string) string {
	if v == "" {
		return ""
	}
	return "（版本 " + v + "）"
}

// Apply downloads and applies the given version package. The caller must have
// successfully called Reserve first and must Release afterwards.
func (s *UpdateService) Apply(version string, h *TaskHandle) (*model.UpdateOperation, error) {
	s.mu.Lock()
	source := s.config.SourceURL
	s.mu.Unlock()
	args := []string{"apply", "--source", source, "--version", version}
	args = append(args, s.scriptCommonArgs()...)
	op, err := s.runUpdateScript(args, h)
	s.emitUpdateEvent(op, err)
	return op, err
}

// Rollback executes a rollback plan. The caller must have reserved the service.
func (s *UpdateService) Rollback(plan *RollbackPlan, h *TaskHandle) (*model.UpdateOperation, error) {
	var args []string
	switch plan.Mode {
	case "package":
		s.mu.Lock()
		source := s.config.SourceURL
		s.mu.Unlock()
		args = []string{"apply", "--source", source, "--version", plan.Version, "--record-action", "rollback"}
	case "backup":
		args = []string{"restore", "--backup-dir", plan.BackupDir}
	default:
		return nil, fmt.Errorf("%w: 未知的回退方式", ErrUpdateInvalid)
	}
	args = append(args, s.scriptCommonArgs()...)
	op, err := s.runUpdateScript(args, h)
	s.emitUpdateEvent(op, err)
	return op, err
}

// Version returns the running version captured at daemon startup.
func (s *UpdateService) RunningVersion() string {
	return s.runningVer
}
