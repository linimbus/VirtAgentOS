package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"virtagentos/internal/model"
	"virtagentos/internal/service"
)

func writeUpdateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrUpdateBusy):
		writeErr(w, http.StatusConflict, "update_busy", err.Error())
	case errors.Is(err, service.ErrUpdateInvalid):
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, service.ErrUpdateNotFound):
		writeErr(w, http.StatusNotFound, "not_found", err.Error())
	case errors.Is(err, service.ErrUpdateConflict):
		writeErr(w, http.StatusConflict, "conflict", err.Error())
	default:
		writeErr(w, http.StatusBadGateway, "update_source_error", err.Error())
	}
}

func (s *Server) handleSystemUpdateGet(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.app.Update.Status())
}

func (s *Server) handleSystemUpdateConfigPut(w http.ResponseWriter, r *http.Request) {
	var req model.UpdateConfigRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	cfg, err := s.app.Update.SaveConfig(req)
	s.auditOp(r, "system.update.config", "system", "update", map[string]any{"sourceUrl": req.SourceURL}, err)
	if err != nil {
		writeUpdateError(w, err)
		return
	}
	if s.app.Events != nil {
		s.app.Events.Add("system.update.config", "info", "system", "update",
			"更新源配置已保存", fmt.Sprintf("sourceUrl=%s autoReboot=%v", cfg.SourceURL, cfg.AutoReboot))
	}
	writeJSON(w, http.StatusOK, s.app.Update.Status())
}

func (s *Server) handleSystemUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var req model.UpdateConfigRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if strings.TrimSpace(req.SourceURL) != "" || req.AutoReboot != nil {
			if _, err := s.app.Update.SaveConfig(req); err != nil {
				writeUpdateError(w, err)
				return
			}
		}
	}
	if _, err := s.app.Update.CheckSource(true); err != nil {
		writeUpdateError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.app.Update.Status())
}

func (s *Server) handleSystemUpdateApply(w http.ResponseWriter, r *http.Request) {
	var req model.UpdateApplyRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.app.Update.Reserve(); err != nil {
		writeUpdateError(w, err)
		return
	}
	version, err := s.app.Update.ResolveApplyVersion(req.Version)
	if err != nil {
		s.app.Update.Release()
		writeUpdateError(w, err)
		return
	}
	task := s.submitTask(r, "system.update", "system", "version:"+version, "system.update.apply",
		map[string]any{"version": version},
		func(_ context.Context, h *service.TaskHandle) (any, error) {
			defer s.app.Update.Release()
			return s.app.Update.Apply(version, h)
		})
	writeTaskAccepted(w, task)
}

func (s *Server) handleSystemUpdateRollback(w http.ResponseWriter, r *http.Request) {
	var req model.UpdateRollbackRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.app.Update.Reserve(); err != nil {
		writeUpdateError(w, err)
		return
	}
	plan, err := s.app.Update.PlanRollback(req)
	if err != nil {
		s.app.Update.Release()
		writeUpdateError(w, err)
		return
	}
	params := map[string]any{"version": plan.Version, "mode": plan.Mode}
	task := s.submitTask(r, "system.rollback", "system", "version:"+plan.Version, "system.update.rollback",
		params,
		func(_ context.Context, h *service.TaskHandle) (any, error) {
			defer s.app.Update.Release()
			return s.app.Update.Rollback(plan, h)
		})
	writeTaskAccepted(w, task)
}
