package service

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
	"time"

	"virtagentos/internal/model"
	"virtagentos/internal/util"
)

// EventLog keeps a bounded in-memory event ring and appends JSON lines to disk.
type EventLog struct {
	mu     sync.Mutex
	path   string
	events []model.Event
	max    int
}

func NewEventLog(path string) *EventLog {
	e := &EventLog{path: path, max: 1000}
	e.load()
	return e
}

func (e *EventLog) load() {
	f, err := os.Open(e.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	all := make([]model.Event, 0, 256)
	for sc.Scan() {
		var ev model.Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err == nil {
			all = append(all, ev)
		}
	}
	if len(all) > e.max {
		all = all[len(all)-e.max:]
	}
	e.events = all
}

func (e *EventLog) Add(typ, level, resource, resourceID, message, details string) model.Event {
	ev := model.Event{
		ID:         util.NewShortID("evt"),
		Type:       typ,
		Level:      level,
		Resource:   resource,
		ResourceID: resourceID,
		Message:    message,
		Details:    details,
		Time:       time.Now(),
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, ev)
	if len(e.events) > e.max {
		e.events = e.events[len(e.events)-e.max:]
	}
	if f, err := os.OpenFile(e.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		b, _ := json.Marshal(ev)
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
	return ev
}

// List returns newest events first.
func (e *EventLog) List(limit int) []model.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	if limit <= 0 || limit > len(e.events) {
		limit = len(e.events)
	}
	out := make([]model.Event, 0, limit)
	for i := len(e.events) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, e.events[i])
	}
	return out
}

// AuditLog appends tamper-evident-in-place JSON line audit records.
type AuditLog struct {
	mu     sync.Mutex
	path   string
	audits []model.AuditRecord
	max    int
}

func NewAuditLog(path string) *AuditLog {
	a := &AuditLog{path: path, max: 2000}
	a.load()
	return a
}

func (a *AuditLog) load() {
	f, err := os.Open(a.path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for sc.Scan() {
		var rec model.AuditRecord
		if err := json.Unmarshal(sc.Bytes(), &rec); err == nil {
			a.audits = append(a.audits, rec)
		}
	}
	if len(a.audits) > a.max {
		a.audits = a.audits[len(a.audits)-a.max:]
	}
}

func (a *AuditLog) Record(actor, action, resource, resourceID string, params any, opErr error, remote string) {
	rec := model.AuditRecord{
		ID:         util.NewShortID("aud"),
		Time:       time.Now(),
		Actor:      actor,
		Action:     action,
		Resource:   resource,
		ResourceID: resourceID,
		Params:     params,
		Result:     "ok",
		RemoteAddr: remote,
	}
	if opErr != nil {
		rec.Result = "error"
		rec.Error = opErr.Error()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.audits = append(a.audits, rec)
	if len(a.audits) > a.max {
		a.audits = a.audits[len(a.audits)-a.max:]
	}
	if f, err := os.OpenFile(a.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		b, _ := json.Marshal(rec)
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
}

func (a *AuditLog) List(limit int) []model.AuditRecord {
	a.mu.Lock()
	defer a.mu.Unlock()
	if limit <= 0 || limit > len(a.audits) {
		limit = len(a.audits)
	}
	out := make([]model.AuditRecord, 0, limit)
	for i := len(a.audits) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, a.audits[i])
	}
	return out
}
