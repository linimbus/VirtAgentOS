package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

var (
	// ErrScheduleInvalid means the scheduled task request is malformed.
	ErrScheduleInvalid = errors.New("定时任务配置无效")
	// ErrScheduleNotFound means the scheduled task does not exist.
	ErrScheduleNotFound = errors.New("定时任务不存在")
	// ErrScheduleBusy means the scheduled task is currently executing.
	ErrScheduleBusy = errors.New("定时任务正在执行")
)

var (
	scheduleIDRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	scheduleTimeRe = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)
)

const (
	scheduleMaxScriptBytes = 64 * 1024
	scheduleMaxOutputBytes = 16 * 1024
	scheduleMaxRuns        = 50
)

// ScheduleService manages persistent daily/weekly shell script jobs, runs them
// through the task manager and stores bounded execution logs per schedule.
type ScheduleService struct {
	app       *App
	mu        sync.Mutex
	schedules map[string]*model.ScheduledTask
	running   map[string]bool
}

func NewScheduleService(app *App) *ScheduleService {
	s := &ScheduleService{
		app:       app,
		schedules: map[string]*model.ScheduledTask{},
		running:   map[string]bool{},
	}
	if app != nil {
		_ = os.MkdirAll(app.Cfg.ScheduleRunDir(), 0o700)
	}
	s.load()
	return s
}

func (s *ScheduleService) scheduleFile() string {
	if s.app == nil {
		return ""
	}
	return s.app.Cfg.ScheduleFile()
}

func (s *ScheduleService) runFile(id string) string {
	if s.app == nil || !scheduleIDRe.MatchString(id) {
		return ""
	}
	return filepath.Join(s.app.Cfg.ScheduleRunDir(), id+".json")
}

func (s *ScheduleService) load() {
	path := s.scheduleFile()
	if path == "" {
		return
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var list []model.ScheduledTask
	if err := json.Unmarshal(b, &list); err != nil {
		return
	}
	now := time.Now()
	changed := false
	for i := range list {
		t := list[i]
		if !scheduleIDRe.MatchString(t.ID) {
			changed = true
			continue
		}
		if t.TimeoutSeconds <= 0 {
			t.TimeoutSeconds = 300
			changed = true
		}
		if t.LastStatus == "running" {
			t.LastStatus = model.TaskFailed
			t.LastError = "任务因服务重启中断"
			fin := now
			t.LastFinishedAt = &fin
			changed = true
		}
		if t.Enabled {
			if t.NextRunAt == nil || !t.NextRunAt.After(now) {
				next := nextRunAfter(now, &t)
				t.NextRunAt = &next
				changed = true
			}
		} else if t.NextRunAt != nil {
			t.NextRunAt = nil
			changed = true
		}
		cp := t
		s.schedules[t.ID] = &cp
	}
	if changed {
		s.saveLocked()
	}
}

func cloneScheduledTask(t *model.ScheduledTask) *model.ScheduledTask {
	if t == nil {
		return nil
	}
	b, _ := json.Marshal(t)
	var out model.ScheduledTask
	_ = json.Unmarshal(b, &out)
	return &out
}

func (s *ScheduleService) saveLocked() {
	path := s.scheduleFile()
	if path == "" {
		return
	}
	list := make([]*model.ScheduledTask, 0, len(s.schedules))
	for _, t := range s.schedules {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	_ = atomicWritePath(path, append(b, '\n'), 0o600)
}

func (s *ScheduleService) addEvent(typ, level, id, message, details string) {
	if s.app != nil && s.app.Events != nil {
		s.app.Events.Add(typ, level, "schedule", id, message, details)
	}
}

func normalizeScheduleRequest(req model.ScheduledTaskRequest) (model.ScheduledTask, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return model.ScheduledTask{}, fmt.Errorf("%w: 任务名称不能为空", ErrScheduleInvalid)
	}
	if utf8.RuneCountInString(name) > 120 {
		return model.ScheduledTask{}, fmt.Errorf("%w: 任务名称不能超过 120 个字符", ErrScheduleInvalid)
	}
	desc := strings.TrimSpace(req.Description)
	if len(desc) > 2000 {
		return model.ScheduledTask{}, fmt.Errorf("%w: 任务描述过长", ErrScheduleInvalid)
	}
	script := req.Script
	if strings.TrimSpace(script) == "" {
		return model.ScheduledTask{}, fmt.Errorf("%w: 脚本不能为空", ErrScheduleInvalid)
	}
	if len(script) > scheduleMaxScriptBytes {
		return model.ScheduledTask{}, fmt.Errorf("%w: 脚本不能超过 %d 字节", ErrScheduleInvalid, scheduleMaxScriptBytes)
	}
	typ := strings.ToLower(strings.TrimSpace(req.ScheduleType))
	if typ != "daily" && typ != "weekly" {
		return model.ScheduledTask{}, fmt.Errorf("%w: 调度类型必须为 daily 或 weekly", ErrScheduleInvalid)
	}
	tod := strings.TrimSpace(req.TimeOfDay)
	if !scheduleTimeRe.MatchString(tod) {
		return model.ScheduledTask{}, fmt.Errorf("%w: 时间格式必须为 HH:MM（24 小时制）", ErrScheduleInvalid)
	}
	weekday := req.Weekday
	if typ == "weekly" {
		if weekday < 1 || weekday > 7 {
			return model.ScheduledTask{}, fmt.Errorf("%w: 每周调度必须指定星期（1=周一 … 7=周日）", ErrScheduleInvalid)
		}
	} else {
		weekday = 0
	}
	timeout := req.TimeoutSeconds
	if timeout == 0 {
		timeout = 300
	}
	if timeout < 1 || timeout > 3600 {
		return model.ScheduledTask{}, fmt.Errorf("%w: 超时时间必须在 1–3600 秒之间", ErrScheduleInvalid)
	}
	workDir := strings.TrimSpace(req.WorkingDir)
	if workDir != "" {
		workDir = filepath.Clean(workDir)
		if !filepath.IsAbs(workDir) {
			return model.ScheduledTask{}, fmt.Errorf("%w: 工作目录必须为绝对路径", ErrScheduleInvalid)
		}
		fi, err := os.Stat(workDir)
		if err != nil || !fi.IsDir() {
			return model.ScheduledTask{}, fmt.Errorf("%w: 工作目录不存在或不是目录: %s", ErrScheduleInvalid, workDir)
		}
	}
	return model.ScheduledTask{
		Name:           name,
		Description:    desc,
		Script:         script,
		ScheduleType:   typ,
		TimeOfDay:      tod,
		Weekday:        weekday,
		TimeoutSeconds: timeout,
		WorkingDir:     workDir,
		Enabled:        req.Enabled,
	}, nil
}

func (s *ScheduleService) List() []*model.ScheduledTask {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*model.ScheduledTask, 0, len(s.schedules))
	for _, t := range s.schedules {
		out = append(out, cloneScheduledTask(t))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *ScheduleService) Get(id string) (*model.ScheduledTask, error) {
	if !scheduleIDRe.MatchString(id) {
		return nil, ErrScheduleNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.schedules[id]
	if t == nil {
		return nil, ErrScheduleNotFound
	}
	return cloneScheduledTask(t), nil
}

func (s *ScheduleService) Create(req model.ScheduledTaskRequest, actor string) (*model.ScheduledTask, error) {
	norm, err := normalizeScheduleRequest(req)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	t := norm
	t.ID = util.NewUUID()
	t.CreatedAt = now
	t.UpdatedAt = now
	t.CreatedBy = actor
	t.LastStatus = "never"
	if t.Enabled {
		next := nextRunAfter(now, &t)
		t.NextRunAt = &next
	}
	s.mu.Lock()
	s.schedules[t.ID] = &t
	s.saveLocked()
	cp := cloneScheduledTask(&t)
	s.mu.Unlock()
	s.addEvent("schedule.created", "info", t.ID, "创建定时任务: "+cp.Name, cp.ScheduleType+" "+cp.TimeOfDay)
	return cp, nil
}

func (s *ScheduleService) Update(id string, req model.ScheduledTaskRequest) (*model.ScheduledTask, error) {
	if !scheduleIDRe.MatchString(id) {
		return nil, ErrScheduleNotFound
	}
	norm, err := normalizeScheduleRequest(req)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	s.mu.Lock()
	t := s.schedules[id]
	if t == nil {
		s.mu.Unlock()
		return nil, ErrScheduleNotFound
	}
	t.Name = norm.Name
	t.Description = norm.Description
	t.Script = norm.Script
	t.ScheduleType = norm.ScheduleType
	t.TimeOfDay = norm.TimeOfDay
	t.Weekday = norm.Weekday
	t.TimeoutSeconds = norm.TimeoutSeconds
	t.WorkingDir = norm.WorkingDir
	t.Enabled = norm.Enabled
	t.UpdatedAt = now
	if t.Enabled {
		next := nextRunAfter(now, t)
		t.NextRunAt = &next
	} else {
		t.NextRunAt = nil
	}
	s.saveLocked()
	cp := cloneScheduledTask(t)
	s.mu.Unlock()
	s.addEvent("schedule.updated", "info", id, "修改定时任务: "+cp.Name, cp.ScheduleType+" "+cp.TimeOfDay)
	return cp, nil
}

func (s *ScheduleService) SetEnabled(id string, enabled bool) (*model.ScheduledTask, error) {
	if !scheduleIDRe.MatchString(id) {
		return nil, ErrScheduleNotFound
	}
	now := time.Now()
	s.mu.Lock()
	t := s.schedules[id]
	if t == nil {
		s.mu.Unlock()
		return nil, ErrScheduleNotFound
	}
	t.Enabled = enabled
	t.UpdatedAt = now
	if enabled {
		next := nextRunAfter(now, t)
		t.NextRunAt = &next
	} else {
		t.NextRunAt = nil
	}
	s.saveLocked()
	cp := cloneScheduledTask(t)
	s.mu.Unlock()
	typ := "schedule.disabled"
	msg := "停用定时任务: " + cp.Name
	if enabled {
		typ = "schedule.enabled"
		msg = "启用定时任务: " + cp.Name
	}
	s.addEvent(typ, "info", id, msg, "")
	return cp, nil
}

func (s *ScheduleService) Delete(id string) error {
	if !scheduleIDRe.MatchString(id) {
		return ErrScheduleNotFound
	}
	s.mu.Lock()
	t := s.schedules[id]
	if t == nil {
		s.mu.Unlock()
		return ErrScheduleNotFound
	}
	if s.running[id] {
		s.mu.Unlock()
		return ErrScheduleBusy
	}
	name := t.Name
	delete(s.schedules, id)
	s.saveLocked()
	s.mu.Unlock()
	if f := s.runFile(id); f != "" {
		_ = os.Remove(f)
	}
	s.addEvent("schedule.deleted", "info", id, "删除定时任务: "+name, "")
	return nil
}

func (s *ScheduleService) Runs(id string, limit int) ([]model.ScheduleRun, error) {
	if !scheduleIDRe.MatchString(id) {
		return nil, ErrScheduleNotFound
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.schedules[id] == nil {
		return nil, ErrScheduleNotFound
	}
	f := s.runFile(id)
	if f == "" {
		return []model.ScheduleRun{}, nil
	}
	b, err := os.ReadFile(f)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []model.ScheduleRun{}, nil
		}
		return nil, err
	}
	var runs []model.ScheduleRun
	if err := json.Unmarshal(b, &runs); err != nil {
		return []model.ScheduleRun{}, nil
	}
	if len(runs) > limit {
		runs = runs[:limit]
	}
	return runs, nil
}

// Trigger submits an execution of the schedule to the task manager.
func (s *ScheduleService) Trigger(id, trigger, actor string) (*model.Task, error) {
	if !scheduleIDRe.MatchString(id) {
		return nil, ErrScheduleNotFound
	}
	if trigger == "" {
		trigger = "manual"
	}
	s.mu.Lock()
	t := s.schedules[id]
	if t == nil {
		s.mu.Unlock()
		return nil, ErrScheduleNotFound
	}
	if s.running[id] {
		s.mu.Unlock()
		return nil, ErrScheduleBusy
	}
	if s.app == nil || s.app.Tasks == nil {
		s.mu.Unlock()
		return nil, errors.New("任务管理器不可用")
	}
	runID := util.NewUUID()
	s.running[id] = true
	snap := cloneScheduledTask(t)
	s.mu.Unlock()

	params := map[string]any{"scheduleId": id, "runId": runID, "trigger": trigger}
	task := s.app.Tasks.Submit("schedule.run", "schedule", snap.Name, actor, params, func(ctx context.Context, h *TaskHandle) (any, error) {
		defer func() {
			s.mu.Lock()
			delete(s.running, id)
			s.mu.Unlock()
		}()
		start := time.Now()
		s.markRunning(id, runID, start)
		if h != nil {
			h.Update(15, "执行定时脚本")
		}
		run := s.executeScript(ctx, snap, runID, trigger, actor, start)
		s.recordRun(id, run)
		level := "info"
		msg := "定时任务执行成功: " + snap.Name
		if run.Status != model.TaskSucceeded {
			level = "error"
			msg = "定时任务执行失败: " + snap.Name + " (" + run.Status + ")"
		}
		s.addEvent("schedule.run."+run.Status, level, id, msg, run.Error)
		if run.Status != model.TaskSucceeded {
			errMsg := run.Error
			if errMsg == "" {
				errMsg = "脚本执行失败"
			}
			return run, errors.New(errMsg)
		}
		return run, nil
	})
	return task, nil
}

func (s *ScheduleService) markRunning(id, runID string, start time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.schedules[id]
	if t == nil {
		return
	}
	t.LastRunAt = &start
	t.LastFinishedAt = nil
	t.LastStatus = model.TaskRunning
	t.LastError = ""
	t.LastRunID = runID
	s.saveLocked()
}

func (s *ScheduleService) recordRun(id string, run model.ScheduleRun) {
	s.mu.Lock()
	defer s.mu.Unlock()
	runs := []model.ScheduleRun{}
	if f := s.runFile(id); f != "" {
		if b, err := os.ReadFile(f); err == nil {
			_ = json.Unmarshal(b, &runs)
		}
	}
	runs = append([]model.ScheduleRun{run}, runs...)
	if len(runs) > scheduleMaxRuns {
		runs = runs[:scheduleMaxRuns]
	}
	if f := s.runFile(id); f != "" {
		if b, err := json.MarshalIndent(runs, "", "  "); err == nil {
			_ = atomicWritePath(f, append(b, '\n'), 0o600)
		}
	}
	t := s.schedules[id]
	if t == nil {
		return
	}
	t.LastRunAt = &run.StartedAt
	t.LastFinishedAt = &run.FinishedAt
	t.LastStatus = run.Status
	t.LastExitCode = run.ExitCode
	t.LastDurationMs = run.DurationMs
	t.LastError = run.Error
	t.LastRunID = run.ID
	t.RunCount++
	s.saveLocked()
}

type limitedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.limit <= 0 {
		b.limit = scheduleMaxOutputBytes
	}
	remain := b.limit - b.buf.Len()
	if remain > 0 {
		if len(p) <= remain {
			_, _ = b.buf.Write(p)
		} else {
			_, _ = b.buf.Write(p[:remain])
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.buf.String()
	if b.truncated {
		s += "\n...[输出已截断]..."
	}
	return s
}

func (s *ScheduleService) executeScript(parent context.Context, t *model.ScheduledTask, runID, trigger, actor string, start time.Time) model.ScheduleRun {
	timeout := t.TimeoutSeconds
	if timeout <= 0 {
		timeout = 300
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()
	out := &limitedBuffer{limit: scheduleMaxOutputBytes}
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", t.Script)
	if t.WorkingDir != "" {
		cmd.Dir = t.WorkingDir
	}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Env = append(os.Environ(),
		"VIRTAGENT_SCHEDULE_ID="+t.ID,
		"VIRTAGENT_SCHEDULE_NAME="+t.Name,
		"VIRTAGENT_SCHEDULE_RUN_ID="+runID,
		"VIRTAGENT_SCHEDULE_TRIGGER="+trigger,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil && cmd.Process.Pid > 0 {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	err := cmd.Run()
	finish := time.Now()
	run := model.ScheduleRun{
		ID:           runID,
		ScheduleID:   t.ID,
		ScheduleName: t.Name,
		Trigger:      trigger,
		Actor:        actor,
		StartedAt:    start,
		FinishedAt:   finish,
		DurationMs:   finish.Sub(start).Milliseconds(),
		Output:       out.String(),
	}
	if err == nil {
		code := 0
		run.Status = model.TaskSucceeded
		run.ExitCode = &code
		return run
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		run.Status = "timeout"
		run.Error = fmt.Sprintf("脚本执行超时（%d 秒）", timeout)
		return run
	}
	if parent.Err() != nil && errors.Is(parent.Err(), context.Canceled) {
		run.Status = model.TaskCancelled
		run.Error = "任务已取消"
		return run
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code := ee.ExitCode()
		if code < 0 {
			code = 128
			run.Error = "脚本被信号终止"
		} else {
			run.Error = fmt.Sprintf("脚本退出码 %d", code)
		}
		run.Status = model.TaskFailed
		run.ExitCode = &code
		return run
	}
	run.Status = model.TaskFailed
	run.Error = err.Error()
	return run
}

func parseScheduleTime(tod string) (int, int) {
	parts := strings.SplitN(tod, ":", 2)
	if len(parts) != 2 {
		return 0, 0
	}
	var h, m int
	_, _ = fmt.Sscanf(parts[0], "%d", &h)
	_, _ = fmt.Sscanf(parts[1], "%d", &m)
	return h, m
}

// nextRunAfter returns the next scheduled time strictly after now in now's location.
func nextRunAfter(now time.Time, t *model.ScheduledTask) time.Time {
	hh, mm := parseScheduleTime(t.TimeOfDay)
	loc := now.Location()
	base := time.Date(now.Year(), now.Month(), now.Day(), hh, mm, 0, 0, loc)
	if t.ScheduleType == "weekly" {
		cur := int(now.Weekday())
		if cur == 0 {
			cur = 7
		}
		days := (t.Weekday - cur + 7) % 7
		cand := base.AddDate(0, 0, days)
		if !cand.After(now) {
			cand = cand.AddDate(0, 0, 7)
		}
		return cand
	}
	if !base.After(now) {
		base = base.AddDate(0, 0, 1)
	}
	return base
}

// checkDue fires due schedules and advances their next run timestamp.
func (s *ScheduleService) checkDue(now time.Time) []string {
	s.mu.Lock()
	due := []string{}
	changed := false
	for id, t := range s.schedules {
		if !t.Enabled {
			continue
		}
		if t.NextRunAt == nil {
			next := nextRunAfter(now, t)
			t.NextRunAt = &next
			changed = true
			continue
		}
		if !now.Before(*t.NextRunAt) {
			due = append(due, id)
			next := nextRunAfter(now, t)
			t.NextRunAt = &next
			changed = true
		}
	}
	if changed {
		s.saveLocked()
	}
	s.mu.Unlock()
	sort.Strings(due)
	for _, id := range due {
		if _, err := s.Trigger(id, "schedule", "system"); err != nil {
			if s.app != nil && s.app.Logger != nil {
				s.app.Logger.Printf("WARN 定时任务 %s 触发失败: %v", id, err)
			}
			s.addEvent("schedule.skipped", "warning", id, "定时任务未能触发", err.Error())
		}
	}
	return due
}

// Run periodically checks and executes due schedules until ctx is cancelled.
func (s *ScheduleService) Run(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			s.checkDue(now)
		}
	}
}
