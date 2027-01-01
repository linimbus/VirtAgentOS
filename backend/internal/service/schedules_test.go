package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"virtagentos/internal/config"
	"virtagentos/internal/model"
)

func newScheduleTestApp(t *testing.T) *App {
	t.Helper()
	root := t.TempDir()
	events := NewEventLog(filepath.Join(root, "events.jsonl"))
	if err := os.MkdirAll(filepath.Join(root, "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{DataDir: root}
	return &App{
		Cfg:       cfg,
		Events:    events,
		Tasks:     NewTaskManager(filepath.Join(root, "tasks"), events),
		StartTime: time.Now(),
		Version:   "test",
	}
}

func waitScheduleTask(t *testing.T, app *App, taskID string, timeout time.Duration) *model.Task {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		task := app.Tasks.Get(taskID)
		if task != nil && (task.Status == model.TaskSucceeded || task.Status == model.TaskFailed || task.Status == model.TaskCancelled) {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	task := app.Tasks.Get(taskID)
	t.Fatalf("task %s did not finish in %s (last=%+v)", taskID, timeout, task)
	return nil
}

func waitScheduleStatus(t *testing.T, svc *ScheduleService, id, status string, timeout time.Duration) *model.ScheduledTask {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		task, err := svc.Get(id)
		if err == nil && task.LastStatus == status {
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	task, err := svc.Get(id)
	t.Fatalf("schedule %s lastStatus did not become %s (last=%+v err=%v)", id, status, task, err)
	return nil
}

func TestNextRunAfterDailyWeekly(t *testing.T) {
	loc := time.FixedZone("Asia/Shanghai", 8*3600)
	daily := &model.ScheduledTask{ScheduleType: "daily", TimeOfDay: "09:30"}
	cases := []struct {
		now  time.Time
		want time.Time
	}{
		{time.Date(2026, 1, 5, 8, 0, 0, 0, loc), time.Date(2026, 1, 5, 9, 30, 0, 0, loc)},
		{time.Date(2026, 1, 5, 9, 30, 0, 0, loc), time.Date(2026, 1, 6, 9, 30, 0, 0, loc)},
		{time.Date(2026, 1, 5, 10, 0, 0, 0, loc), time.Date(2026, 1, 6, 9, 30, 0, 0, loc)},
	}
	for _, c := range cases {
		got := nextRunAfter(c.now, daily)
		if !got.Equal(c.want) {
			t.Fatalf("daily nextRunAfter(%s) = %s, want %s", c.now, got, c.want)
		}
	}

	// 2026-01-05 is Monday. Weekday 3 = Wednesday.
	weekly := &model.ScheduledTask{ScheduleType: "weekly", TimeOfDay: "18:45", Weekday: 3}
	got := nextRunAfter(time.Date(2026, 1, 5, 10, 0, 0, 0, loc), weekly)
	want := time.Date(2026, 1, 7, 18, 45, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("weekly nextRunAfter = %s, want %s", got, want)
	}
	got = nextRunAfter(time.Date(2026, 1, 7, 18, 45, 0, 0, loc), weekly)
	want = time.Date(2026, 1, 14, 18, 45, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("weekly same-time nextRunAfter = %s, want %s", got, want)
	}
	// Sunday weekday 7: 2026-01-04 is Sunday.
	sunday := &model.ScheduledTask{ScheduleType: "weekly", TimeOfDay: "09:00", Weekday: 7}
	got = nextRunAfter(time.Date(2026, 1, 4, 8, 0, 0, 0, loc), sunday)
	want = time.Date(2026, 1, 4, 9, 0, 0, 0, loc)
	if !got.Equal(want) {
		t.Fatalf("sunday same-day nextRunAfter = %s, want %s", got, want)
	}
}

func TestScheduleCRUDValidationAndPersistence(t *testing.T) {
	app := newScheduleTestApp(t)
	svc := NewScheduleService(app)

	invalid := []model.ScheduledTaskRequest{
		{Name: "", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "09:00", Enabled: true},
		{Name: "x", Script: "   ", ScheduleType: "daily", TimeOfDay: "09:00", Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "hourly", TimeOfDay: "09:00", Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "24:00", Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "9:00", Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "weekly", TimeOfDay: "09:00", Weekday: 0, Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "weekly", TimeOfDay: "09:00", Weekday: 8, Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "09:00", TimeoutSeconds: 4000, Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "09:00", WorkingDir: "relative", Enabled: true},
		{Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "09:00", WorkingDir: filepath.Join(t.TempDir(), "missing"), Enabled: true},
	}
	for i, req := range invalid {
		if _, err := svc.Create(req, "tester"); !errors.Is(err, ErrScheduleInvalid) {
			t.Fatalf("invalid request %d: expected ErrScheduleInvalid, got %v", i, err)
		}
	}

	created, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Daily backup", Description: "nightly script", Script: "echo daily", ScheduleType: "daily",
		TimeOfDay: "02:30", TimeoutSeconds: 0, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if created.ID == "" || created.TimeoutSeconds != 300 || created.LastStatus != "never" || created.NextRunAt == nil || !created.NextRunAt.After(time.Now()) {
		t.Fatalf("unexpected created schedule: %+v", created)
	}
	schedFile := app.Cfg.ScheduleFile()
	if fi, err := os.Stat(schedFile); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("schedules.json missing or wrong mode: %v %v", fi, err)
	}

	updated, err := svc.Update(created.ID, model.ScheduledTaskRequest{
		Name: "Weekly report", Description: "friday", Script: "echo weekly", ScheduleType: "weekly",
		TimeOfDay: "18:45", Weekday: 5, TimeoutSeconds: 60, Enabled: false,
	})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if updated.Name != "Weekly report" || updated.ScheduleType != "weekly" || updated.Weekday != 5 ||
		updated.TimeOfDay != "18:45" || updated.Enabled || updated.NextRunAt != nil || updated.Script != "echo weekly" {
		t.Fatalf("unexpected updated schedule: %+v", updated)
	}
	enabled, err := svc.SetEnabled(created.ID, true)
	if err != nil || !enabled.Enabled || enabled.NextRunAt == nil || !enabled.NextRunAt.After(time.Now()) {
		t.Fatalf("SetEnabled true: %+v err=%v", enabled, err)
	}
	disabled, err := svc.SetEnabled(created.ID, false)
	if err != nil || disabled.Enabled || disabled.NextRunAt != nil {
		t.Fatalf("SetEnabled false: %+v err=%v", disabled, err)
	}
	if _, err := svc.SetEnabled(created.ID, true); err != nil {
		t.Fatal(err)
	}

	// Reopen from disk and confirm persistence.
	svc2 := NewScheduleService(app)
	persisted, err := svc2.Get(created.ID)
	if err != nil || persisted.Name != "Weekly report" || persisted.Weekday != 5 || !persisted.Enabled ||
		persisted.TimeoutSeconds != 60 || persisted.NextRunAt == nil {
		t.Fatalf("reloaded schedule mismatch: %+v err=%v", persisted, err)
	}
	if err := svc2.Delete(created.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc2.Get(created.ID); !errors.Is(err, ErrScheduleNotFound) {
		t.Fatalf("expected not found after delete, got %v", err)
	}
	svc3 := NewScheduleService(app)
	if len(svc3.List()) != 0 {
		t.Fatalf("expected no schedules after reload, got %+v", svc3.List())
	}
	if _, err := svc3.Update("missing", model.ScheduledTaskRequest{
		Name: "x", Script: "echo hi", ScheduleType: "daily", TimeOfDay: "09:00", Enabled: true,
	}); !errors.Is(err, ErrScheduleNotFound) {
		t.Fatalf("expected not found for update missing, got %v", err)
	}
}

func TestScheduleTriggerScriptHistoryTimeoutAndBusy(t *testing.T) {
	app := newScheduleTestApp(t)
	svc := NewScheduleService(app)

	okTask, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Echo task", Script: `printf 'schedule-out:%s' "$VIRTAGENT_SCHEDULE_TRIGGER"; echo err-line >&2`,
		ScheduleType: "daily", TimeOfDay: "03:00", TimeoutSeconds: 5, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	task, err := svc.Trigger(okTask.ID, "manual", "tester")
	if err != nil {
		t.Fatalf("Trigger: %v", err)
	}
	finished := waitScheduleTask(t, app, task.ID, 5*time.Second)
	if finished.Status != model.TaskSucceeded || len(finished.Result) == 0 {
		t.Fatalf("expected successful task with result, got %+v", finished)
	}
	after := waitScheduleStatus(t, svc, okTask.ID, model.TaskSucceeded, 5*time.Second)
	if after.LastExitCode == nil || *after.LastExitCode != 0 || after.RunCount != 1 || after.LastRunAt == nil || after.LastDurationMs < 0 {
		t.Fatalf("unexpected schedule after success: %+v", after)
	}
	runs, err := svc.Runs(okTask.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Trigger != "manual" || runs[0].Actor != "tester" ||
		!strings.Contains(runs[0].Output, "schedule-out:manual") || !strings.Contains(runs[0].Output, "err-line") {
		t.Fatalf("unexpected run history: %+v err=%v", runs, err)
	}

	failTask, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Fail task", Script: "echo failing-output; exit 7",
		ScheduleType: "daily", TimeOfDay: "03:05", TimeoutSeconds: 5, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	task, err = svc.Trigger(failTask.ID, "manual", "tester")
	if err != nil {
		t.Fatal(err)
	}
	finished = waitScheduleTask(t, app, task.ID, 5*time.Second)
	if finished.Status != model.TaskFailed || finished.Error == "" || len(finished.Result) == 0 {
		t.Fatalf("expected failed task with result/error, got %+v", finished)
	}
	failedSched := waitScheduleStatus(t, svc, failTask.ID, model.TaskFailed, 5*time.Second)
	if failedSched.LastExitCode == nil || *failedSched.LastExitCode != 7 || failedSched.LastError == "" {
		t.Fatalf("unexpected failed schedule: %+v", failedSched)
	}
	failRuns, _ := svc.Runs(failTask.ID, 10)
	if len(failRuns) != 1 || failRuns[0].Status != model.TaskFailed || !strings.Contains(failRuns[0].Output, "failing-output") {
		t.Fatalf("unexpected failed run history: %+v", failRuns)
	}

	timeoutTask, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Timeout task", Script: "echo start-timeout; sleep 3; echo done",
		ScheduleType: "daily", TimeOfDay: "03:10", TimeoutSeconds: 1, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	task, err = svc.Trigger(timeoutTask.ID, "manual", "tester")
	if err != nil {
		t.Fatal(err)
	}
	finished = waitScheduleTask(t, app, task.ID, 8*time.Second)
	if finished.Status != model.TaskFailed {
		t.Fatalf("expected timeout task failed, got %+v", finished)
	}
	timed := waitScheduleStatus(t, svc, timeoutTask.ID, "timeout", 5*time.Second)
	if timed.LastError == "" || !strings.Contains(timed.LastError, "超时") || time.Since(start) > 8*time.Second {
		t.Fatalf("unexpected timeout schedule: %+v elapsed=%s", timed, time.Since(start))
	}

	busyTask, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Busy task", Script: "echo start-busy; sleep 1; echo end-busy",
		ScheduleType: "daily", TimeOfDay: "03:15", TimeoutSeconds: 5, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	task, err = svc.Trigger(busyTask.ID, "manual", "tester")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Trigger(busyTask.ID, "manual", "tester"); !errors.Is(err, ErrScheduleBusy) {
		t.Fatalf("expected ErrScheduleBusy on concurrent trigger, got %v", err)
	}
	if err := svc.Delete(busyTask.ID); !errors.Is(err, ErrScheduleBusy) {
		t.Fatalf("expected ErrScheduleBusy on delete while running, got %v", err)
	}
	finished = waitScheduleTask(t, app, task.ID, 5*time.Second)
	if finished.Status != model.TaskSucceeded {
		t.Fatalf("busy task did not succeed: %+v", finished)
	}
	waitScheduleStatus(t, svc, busyTask.ID, model.TaskSucceeded, 5*time.Second)
	if err := svc.Delete(busyTask.ID); err != nil {
		t.Fatalf("Delete after finish: %v", err)
	}
	if _, err := os.Stat(filepath.Join(app.Cfg.ScheduleRunDir(), busyTask.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("expected schedule run file removed after delete, err=%v", err)
	}
	// Events should include schedule events.
	events := app.Events.List(100)
	foundSuccess := false
	for _, ev := range events {
		if ev.Type == "schedule.run.succeeded" {
			foundSuccess = true
			break
		}
	}
	if !foundSuccess {
		t.Fatalf("expected schedule.run.succeeded event, got %+v", events)
	}
}

func TestScheduleDueExecutionAndDisabledSkip(t *testing.T) {
	app := newScheduleTestApp(t)
	svc := NewScheduleService(app)
	created, err := svc.Create(model.ScheduledTaskRequest{
		Name: "Due task", Script: "echo due-ok", ScheduleType: "daily", TimeOfDay: "04:00",
		TimeoutSeconds: 5, Enabled: true,
	}, "admin")
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Minute)
	svc.mu.Lock()
	svc.schedules[created.ID].NextRunAt = &past
	svc.mu.Unlock()
	due := svc.checkDue(time.Now())
	if len(due) != 1 || due[0] != created.ID {
		t.Fatalf("expected due schedule %s, got %v", created.ID, due)
	}
	dueAfter := waitScheduleStatus(t, svc, created.ID, model.TaskSucceeded, 5*time.Second)
	if dueAfter.RunCount != 1 || dueAfter.NextRunAt == nil || !dueAfter.NextRunAt.After(time.Now()) {
		t.Fatalf("unexpected due schedule state: %+v", dueAfter)
	}
	runs, err := svc.Runs(created.ID, 10)
	if err != nil || len(runs) != 1 || runs[0].Trigger != "schedule" || runs[0].Actor != "system" {
		t.Fatalf("unexpected due run history: %+v err=%v", runs, err)
	}

	disabled, err := svc.SetEnabled(created.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.schedules[disabled.ID].NextRunAt = &past
	svc.mu.Unlock()
	if got := svc.checkDue(time.Now()); len(got) != 0 {
		t.Fatalf("disabled schedule must not trigger, got %v", got)
	}

	// A persisted enabled schedule with a stale NextRunAt must be moved into the future on load.
	_, err = svc.SetEnabled(created.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	svc.mu.Lock()
	svc.schedules[created.ID].NextRunAt = &past
	svc.saveLocked()
	svc.mu.Unlock()
	reloaded := NewScheduleService(app)
	got, err := reloaded.Get(created.ID)
	if err != nil || got.NextRunAt == nil || !got.NextRunAt.After(time.Now()) {
		t.Fatalf("stale nextRunAt was not advanced on reload: %+v err=%v", got, err)
	}
	if due := reloaded.checkDue(time.Now()); len(due) != 0 {
		t.Fatalf("reloaded schedule should not immediately catch up stale run, got %v", due)
	}
}
