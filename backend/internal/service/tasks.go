package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

// TaskManager runs asynchronous operations, tracks progress and persists task records.
type TaskManager struct {
	mu      sync.Mutex
	dir     string
	tasks   map[string]*model.Task
	cancels map[string]context.CancelFunc
	events  *EventLog
}

type TaskHandle struct {
	tm *TaskManager
	id string
}

func NewTaskManager(dir string, events *EventLog) *TaskManager {
	tm := &TaskManager{
		dir:     dir,
		tasks:   make(map[string]*model.Task),
		cancels: make(map[string]context.CancelFunc),
		events:  events,
	}
	tm.load()
	return tm
}

func (tm *TaskManager) load() {
	entries, err := os.ReadDir(tm.dir)
	if err != nil {
		return
	}
	for _, en := range entries {
		if en.IsDir() || filepath.Ext(en.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(tm.dir, en.Name()))
		if err != nil {
			continue
		}
		var t model.Task
		if json.Unmarshal(b, &t) != nil || t.ID == "" {
			continue
		}
		// Tasks that were in flight when the daemon stopped cannot be resumed.
		if t.Status == model.TaskQueued || t.Status == model.TaskRunning {
			now := time.Now()
			t.Status = model.TaskFailed
			t.Error = "任务因服务重启而中断"
			t.Message = "任务因服务重启而中断"
			t.FinishedAt = &now
			t.Steps = append(t.Steps, model.TaskStep{Name: "interrupted", Status: "failed", Message: "服务重启", Time: now})
		}
		tm.tasks[t.ID] = &t
	}
}

func cloneTask(t *model.Task) *model.Task {
	if t == nil {
		return nil
	}
	b, _ := json.Marshal(t)
	var out model.Task
	_ = json.Unmarshal(b, &out)
	return &out
}

func (tm *TaskManager) saveLocked(t *model.Task) {
	b, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(tm.dir, t.ID+".json"), b, 0o644)
}

// Submit queues a task and runs fn in the background. fn should call
// handle.Update to report progress. The returned value is stored as result.
func (tm *TaskManager) Submit(typ, resourceType, resourceName, actor string, params any, fn func(ctx context.Context, h *TaskHandle) (any, error)) *model.Task {
	id := util.NewUUID()
	now := time.Now()
	t := &model.Task{
		ID:           id,
		Type:         typ,
		Status:       model.TaskQueued,
		Progress:     0,
		Message:      "任务已排队",
		ResourceType: resourceType,
		ResourceName: resourceName,
		Actor:        actor,
		CreatedAt:    now,
		Steps:        []model.TaskStep{{Name: "queued", Status: "succeeded", Message: "任务已创建", Time: now}},
	}
	if params != nil {
		if b, err := json.Marshal(params); err == nil {
			t.Params = b
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	tm.mu.Lock()
	tm.tasks[id] = t
	tm.cancels[id] = cancel
	tm.saveLocked(t)
	tm.mu.Unlock()
	if tm.events != nil {
		tm.events.Add("task.created", "info", "task", id, "创建任务: "+typ+" ("+resourceName+")", "")
	}

	go func() {
		defer func() {
			if r := recover(); r != nil {
				tm.finish(id, nil, "panic", "任务发生内部错误")
				cancel()
			}
		}()
		tm.mu.Lock()
		t := tm.tasks[id]
		start := time.Now()
		t.Status = model.TaskRunning
		t.StartedAt = &start
		t.Message = "任务执行中"
		t.Progress = 5
		t.Steps = append(t.Steps, model.TaskStep{Name: "start", Status: "succeeded", Message: "开始执行", Time: start})
		tm.saveLocked(t)
		tm.mu.Unlock()

		h := &TaskHandle{tm: tm, id: id}
		result, err := fn(ctx, h)
		if ctx.Err() == context.Canceled {
			tm.finish(id, nil, model.TaskCancelled, "任务已取消")
			return
		}
		if err != nil {
			tm.finish(id, nil, "error", err.Error())
			return
		}
		tm.finish(id, result, "", "")
		cancel()
	}()

	return cloneTask(t)
}

func (tm *TaskManager) finish(id string, result any, errKind, errMsg string) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t := tm.tasks[id]
	if t == nil {
		return
	}
	now := time.Now()
	t.FinishedAt = &now
	if errKind == "error" {
		t.Status = model.TaskFailed
		t.Error = errMsg
		t.Message = "任务失败: " + errMsg
		t.Steps = append(t.Steps, model.TaskStep{Name: "failed", Status: "failed", Message: errMsg, Time: now})
	} else if errKind == "panic" {
		t.Status = model.TaskFailed
		t.Error = "任务发生内部错误: " + errMsg
		t.Message = t.Error
		t.Steps = append(t.Steps, model.TaskStep{Name: "failed", Status: "failed", Message: t.Error, Time: now})
	} else if errKind == model.TaskCancelled {
		t.Status = model.TaskCancelled
		t.Message = errMsg
		t.Steps = append(t.Steps, model.TaskStep{Name: "cancelled", Status: "cancelled", Message: errMsg, Time: now})
	} else {
		t.Status = model.TaskSucceeded
		t.Progress = 100
		t.Message = "任务完成"
		t.Steps = append(t.Steps, model.TaskStep{Name: "done", Status: "succeeded", Message: "任务完成", Time: now})
		if result != nil {
			if b, err := json.Marshal(result); err == nil {
				t.Result = b
			}
		}
	}
	tm.saveLocked(t)
	if tm.events != nil {
		level := "info"
		if t.Status == model.TaskFailed {
			level = "error"
		}
		tm.events.Add("task."+t.Status, level, "task", id, "任务 "+t.Type+" "+t.Message, t.Error)
	}
	delete(tm.cancels, id)
}

func (h *TaskHandle) Update(progress int, message string) {
	if progress < 0 {
		progress = 0
	}
	if progress > 99 {
		progress = 99
	}
	tm := h.tm
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t := tm.tasks[h.id]
	if t == nil {
		return
	}
	if progress > t.Progress {
		t.Progress = progress
	}
	if message != "" {
		t.Message = message
		t.Steps = append(t.Steps, model.TaskStep{Name: "progress", Status: "running", Message: message, Time: time.Now()})
	}
	tm.saveLocked(t)
}

func (h *TaskHandle) Step(name, status, message string) {
	tm := h.tm
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t := tm.tasks[h.id]
	if t == nil {
		return
	}
	t.Steps = append(t.Steps, model.TaskStep{Name: name, Status: status, Message: message, Time: time.Now()})
	tm.saveLocked(t)
}

func (h *TaskHandle) SetResource(id, name string) {
	tm := h.tm
	tm.mu.Lock()
	defer tm.mu.Unlock()
	t := tm.tasks[h.id]
	if t == nil {
		return
	}
	if id != "" {
		t.ResourceID = id
	}
	if name != "" {
		t.ResourceName = name
	}
	tm.saveLocked(t)
}

func (tm *TaskManager) Cancel(id string) error {
	tm.mu.Lock()
	cancel := tm.cancels[id]
	t := tm.tasks[id]
	tm.mu.Unlock()
	if t == nil {
		return os.ErrNotExist
	}
	if t.Type == "system.update" || t.Type == "system.rollback" {
		return errors.New("系统更新/回退任务不可取消")
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

func (tm *TaskManager) Get(id string) *model.Task {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return cloneTask(tm.tasks[id])
}

func (tm *TaskManager) List(limit int) []*model.Task {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	out := make([]*model.Task, 0, len(tm.tasks))
	for _, t := range tm.tasks {
		out = append(out, cloneTask(t))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (tm *TaskManager) Prune(keep int) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if keep <= 0 || len(tm.tasks) <= keep {
		return
	}
	all := make([]*model.Task, 0, len(tm.tasks))
	for _, t := range tm.tasks {
		all = append(all, t)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].CreatedAt.After(all[j].CreatedAt) })
	for _, t := range all[keep:] {
		if t.Status == model.TaskQueued || t.Status == model.TaskRunning {
			continue
		}
		delete(tm.tasks, t.ID)
		_ = os.Remove(filepath.Join(tm.dir, t.ID+".json"))
	}
}
