package api

import (
	"errors"
	"net/http"

	"virtagentos/internal/model"
	"virtagentos/internal/service"
)

func (s *Server) handleVMVNCShareGet(w http.ResponseWriter, r *http.Request) {
	info, err := s.app.VMs.VNCShareInfo(r.PathValue("id"), requestAuthority(r))
	if err != nil {
		opError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleVMVNCSharePut(w http.ResponseWriter, r *http.Request) {
	var req model.UpdateVNCShareRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	id := r.PathValue("id")
	vm, err := s.app.VMs.UpdateVNCShare(id, req, requestAuthority(r))
	params := map[string]any{
		"vm":              id,
		"enabled":         req.Enabled,
		"port":            req.Port,
		"auth":            req.Auth,
		"tls":             req.TLS,
		"passwordChanged": req.Password != "",
		"clearPassword":   req.ClearPassword,
	}
	s.auditOp(r, "vm.vnc_share.update", "vm", id, params, err)
	if err != nil {
		switch {
		case errors.Is(err, service.ErrVNCSharePortUnavailable):
			writeErr(w, http.StatusConflict, "port_unavailable", err.Error())
		case errors.Is(err, service.ErrVNCShareInvalid):
			writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		default:
			opError(w, err)
		}
		return
	}
	info, ierr := s.app.VMs.VNCShareInfo(vm.ID, requestAuthority(r))
	if ierr != nil {
		writeJSON(w, http.StatusOK, vm)
		return
	}
	writeJSON(w, http.StatusOK, info)
}
