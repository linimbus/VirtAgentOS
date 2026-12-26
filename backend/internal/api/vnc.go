package api

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// handleVMVNC authenticates the request, connects to the VM's loopback VNC
// server, and relays the RFB protocol over a WebSocket (binary frames).
func (s *Server) handleVMVNC(w http.ResponseWriter, r *http.Request) {
	user, err := s.authenticate(r)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized", "未登录或登录已过期")
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		ou, perr := url.Parse(origin)
		if perr != nil || !strings.EqualFold(ou.Host, r.Host) {
			writeErr(w, http.StatusForbidden, "forbidden", "WebSocket Origin 不被允许")
			return
		}
	}
	id := r.PathValue("id")
	target, err := s.app.VMs.VNCTarget(id)
	if err != nil {
		opError(w, err)
		return
	}
	backend, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "vnc_unavailable", "VNC 后端未就绪: "+err.Error())
		return
	}
	ws, err := upgradeWebSocket(w, r)
	if err != nil {
		_ = backend.Close()
		if errors.Is(err, errWSHijacked) {
			return
		}
		writeErr(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.app.Audit.Record(user.Username, "vm.vnc.connect", "vm", id, map[string]any{"vm": id}, nil, r.RemoteAddr)
	proxyVNCSession(ws, backend)
}

func proxyVNCSession(ws *wsConn, backend net.Conn) {
	done := make(chan struct{}, 2)
	go func() {
		defer func() { done <- struct{}{} }()
		for {
			data, err := ws.ReadMessage()
			if err != nil {
				return
			}
			if len(data) == 0 {
				continue
			}
			if _, err := backend.Write(data); err != nil {
				return
			}
		}
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 64*1024)
		for {
			n, err := backend.Read(buf)
			if n > 0 {
				if werr := ws.WriteBinary(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					ws.CloseWithCode(1000, "")
				}
				return
			}
		}
	}()
	<-done
	_ = ws.Close()
	_ = backend.Close()
	<-done
}
