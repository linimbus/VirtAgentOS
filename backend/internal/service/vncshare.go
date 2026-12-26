package service

import (
	"crypto/des"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"virtagentos/internal/model"
)

// ErrVNCSharePortUnavailable marks conflicts or bind failures for the external
// per-VM VNC listener so the API can return HTTP 409.
var ErrVNCSharePortUnavailable = errors.New("VNC 开放端口不可用")

// ErrVNCShareInvalid marks invalid VNC share configuration input (HTTP 400).
var ErrVNCShareInvalid = errors.New("VNC 开放链接配置无效")

var errVNCAuthFailed = errors.New("VNC 认证失败")

const rfbVersion38 = "RFB 003.008\n"

// VNCShareStatus is the live state of one VM's external VNC listener.
type VNCShareStatus struct {
	Listening     bool
	ListenAddress string
	Error         string
}

// VNCShareManager owns the per-VM external TCP VNC proxy listeners. Each
// listener terminates optional TLS (VeNCrypt) and authentication and then
// relays the RFB stream to the VM's loopback QEMU VNC backend.
type VNCShareManager struct {
	app *App

	mu        sync.Mutex
	listeners map[string]*vncShareListener
	errors    map[string]string

	tlsMu          sync.Mutex
	tlsConfig      *tls.Config
	tlsFingerprint string
}

func NewVNCShareManager(app *App) *VNCShareManager {
	return &VNCShareManager{
		app:       app,
		listeners: map[string]*vncShareListener{},
		errors:    map[string]string{},
	}
}

// Reconcile applies the persisted VNC share configuration of every VM. It is
// safe to call repeatedly; unchanged listeners and active sessions are left
// untouched.
func (m *VNCShareManager) Reconcile() {
	if m == nil || m.app == nil || m.app.VMs == nil {
		return
	}
	// Hold the VM service lock while reconciling so a concurrent UpdateVNCShare
	// cannot be overwritten with a stale snapshot. Lock order is always
	// VMService.mu -> VNCShareManager.mu.
	vms := m.app.VMs
	vms.mu.Lock()
	defer vms.mu.Unlock()
	for _, vm := range vms.vms {
		password := vms.vncSharePassword(vm.ID)
		if err := m.Apply(vm.ID, vm.Name, vm.VNCShare, password); err != nil {
			m.recordError(vm.ID, err)
			if m.app.Logger != nil {
				m.app.Logger.Printf("WARN VNC 开放链接 %s: %v", vm.Name, err)
			}
		} else {
			m.ClearError(vm.ID)
		}
	}
}

func (m *VNCShareManager) recordError(vmID string, err error) {
	m.mu.Lock()
	m.errors[vmID] = err.Error()
	m.mu.Unlock()
}

// ClearError clears the last listener error for a VM.
func (m *VNCShareManager) ClearError(vmID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	delete(m.errors, vmID)
	m.mu.Unlock()
}

func (m *VNCShareManager) Status(vmID string) VNCShareStatus {
	if m == nil {
		return VNCShareStatus{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := VNCShareStatus{Error: m.errors[vmID]}
	if l := m.listeners[vmID]; l != nil {
		st.Listening = true
		st.ListenAddress = l.ln.Addr().String()
	}
	return st
}

func (m *VNCShareManager) Fingerprint() string {
	if m == nil {
		return ""
	}
	m.tlsMu.Lock()
	defer m.tlsMu.Unlock()
	return m.tlsFingerprint
}

type vncShareSettings struct {
	vmID      string
	vmName    string
	port      int
	auth      string
	password  string
	tls       bool
	tlsConfig *tls.Config
}

func sameVNCShareSettings(a, b vncShareSettings) bool {
	return a.vmID == b.vmID && a.vmName == b.vmName && a.port == b.port &&
		a.auth == b.auth && a.password == b.password && a.tls == b.tls &&
		(a.tlsConfig == nil) == (b.tlsConfig == nil)
}

func (m *VNCShareManager) listenHost() string {
	host := strings.TrimSpace(m.app.Cfg.VNCShareListen)
	if host == "" || host == "*" {
		return "0.0.0.0"
	}
	host = strings.TrimPrefix(host, "[")
	host = strings.TrimSuffix(host, "]")
	return host
}

func (m *VNCShareManager) listenPort(port int) (net.Listener, string, error) {
	host := m.listenHost()
	network := "tcp"
	if !strings.Contains(host, ":") {
		network = "tcp4"
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	// Go enables SO_REUSEADDR for TCP listeners, which on Linux allows binding
	// 0.0.0.0:port even while another process (e.g. the QEMU VNC backend) listens
	// on 127.0.0.1:port. Refuse any port that already has a listener at all.
	if portHasListener(port) {
		return nil, addr, fmt.Errorf("端口 %d 已有进程监听", port)
	}
	ln, err := net.Listen(network, addr)
	return ln, addr, err
}

// portHasListener reports whether any TCP socket is in LISTEN state on the
// given port (all local addresses, IPv4 and IPv6), using Linux /proc.
func portHasListener(port int) bool {
	if port <= 0 {
		return false
	}
	for _, path := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		lines := strings.Split(string(data), "\n")
		for _, line := range lines[1:] {
			fields := strings.Fields(line)
			if len(fields) < 4 || fields[3] != "0A" { // 0A == TCP_LISTEN
				continue
			}
			idx := strings.LastIndex(fields[1], ":")
			if idx < 0 {
				continue
			}
			p, err := strconv.ParseInt(fields[1][idx+1:], 16, 32)
			if err == nil && int(p) == port {
				return true
			}
		}
	}
	return false
}

// PortAvailable probes whether the configured external listen address can bind
// the given TCP port.
func (m *VNCShareManager) PortAvailable(port int) bool {
	if m == nil || port < 1024 || port > 65535 {
		return false
	}
	ln, _, err := m.listenPort(port)
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

// Apply creates, updates or stops the external VNC listener for one VM.
func (m *VNCShareManager) Apply(vmID, vmName string, cfg model.VNCShareConfig, password string) error {
	if m == nil {
		return nil
	}
	cfg.Auth = normalizeVNCAuth(cfg.Auth)
	if cfg.Enabled {
		if cfg.Port < 1024 || cfg.Port > 65535 {
			return fmt.Errorf("VNC 开放端口必须在 1024-65535 之间")
		}
		if cfg.Auth == model.VNCShareAuthPassword && password == "" {
			return errors.New("启用密码认证前必须设置 VNC 密码")
		}
	}
	if cfg.Auth != model.VNCShareAuthPassword {
		password = ""
	}
	desired := vncShareSettings{
		vmID:     vmID,
		vmName:   vmName,
		port:     cfg.Port,
		auth:     cfg.Auth,
		password: password,
		tls:      cfg.TLS,
	}
	if cfg.Enabled && cfg.TLS {
		tc, _, err := m.ensureTLS()
		if err != nil {
			return fmt.Errorf("准备 VNC TLS 证书失败: %w", err)
		}
		desired.tlsConfig = tc
	}

	m.mu.Lock()
	existing := m.listeners[vmID]
	if !cfg.Enabled {
		var old *vncShareListener
		if existing != nil {
			delete(m.listeners, vmID)
			old = existing
		}
		m.mu.Unlock()
		if old != nil {
			old.close()
		}
		return nil
	}
	if existing != nil && existing.port == cfg.Port {
		if !sameVNCShareSettings(existing.settings, desired) {
			existing.update(desired)
		}
		m.mu.Unlock()
		return nil
	}

	ln, addr, err := m.listenPort(cfg.Port)
	if err != nil {
		m.mu.Unlock()
		return fmt.Errorf("%w: 端口 %d 无法监听（%s 可能已被占用）: %v", ErrVNCSharePortUnavailable, cfg.Port, addr, err)
	}
	nl := newVNCShareListener(m, desired, ln)
	m.listeners[vmID] = nl
	old := existing
	m.mu.Unlock()

	if old != nil {
		old.close()
	}
	nl.start()
	return nil
}

// Remove closes and forgets the listener and error state of a deleted VM.
func (m *VNCShareManager) Remove(vmID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	l := m.listeners[vmID]
	delete(m.listeners, vmID)
	delete(m.errors, vmID)
	m.mu.Unlock()
	if l != nil {
		l.close()
	}
}

// Close stops every external VNC listener.
func (m *VNCShareManager) Close() {
	if m == nil {
		return
	}
	m.mu.Lock()
	ls := make([]*vncShareListener, 0, len(m.listeners))
	for _, l := range m.listeners {
		ls = append(ls, l)
	}
	m.listeners = map[string]*vncShareListener{}
	m.mu.Unlock()
	for _, l := range ls {
		l.close()
	}
}

type vncShareListener struct {
	mgr *VNCShareManager
	ln  net.Listener

	mu       sync.Mutex
	port     int
	settings vncShareSettings
	conns    map[net.Conn]struct{}
	closed   bool
}

func newVNCShareListener(mgr *VNCShareManager, settings vncShareSettings, ln net.Listener) *vncShareListener {
	return &vncShareListener{
		mgr:      mgr,
		ln:       ln,
		port:     settings.port,
		settings: settings,
		conns:    map[net.Conn]struct{}{},
	}
}

func (l *vncShareListener) start() {
	go l.serve()
}

func (l *vncShareListener) update(settings vncShareSettings) {
	l.mu.Lock()
	l.settings = settings
	conns := make([]net.Conn, 0, len(l.conns))
	for c := range l.conns {
		conns = append(conns, c)
	}
	l.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (l *vncShareListener) close() {
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		return
	}
	l.closed = true
	_ = l.ln.Close()
	conns := make([]net.Conn, 0, len(l.conns))
	for c := range l.conns {
		conns = append(conns, c)
	}
	l.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

func (l *vncShareListener) serve() {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return
		}
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.SetNoDelay(true)
			_ = tc.SetKeepAlive(true)
			_ = tc.SetKeepAlivePeriod(30 * time.Second)
		}
		l.mu.Lock()
		if l.closed {
			l.mu.Unlock()
			_ = conn.Close()
			return
		}
		l.conns[conn] = struct{}{}
		settings := l.settings
		l.mu.Unlock()
		go func(c net.Conn, s vncShareSettings) {
			defer func() {
				l.mu.Lock()
				delete(l.conns, c)
				l.mu.Unlock()
				_ = c.Close()
			}()
			l.mgr.handleConn(c, s)
		}(conn, settings)
	}
}

func (m *VNCShareManager) handleConn(raw net.Conn, cfg vncShareSettings) {
	defer raw.Close()
	remote := raw.RemoteAddr().String()

	// Do not expose any RFB data when the VM backend is not available.
	target, err := m.app.VMs.VNCTarget(cfg.vmID)
	if err != nil {
		return
	}

	_ = raw.SetDeadline(time.Now().Add(15 * time.Second))
	clientConn, _, err := m.serverHandshake(raw, cfg)
	if err != nil {
		if errors.Is(err, errVNCAuthFailed) {
			m.app.Audit.Record("anonymous", "vm.vnc_share.auth_failed", "vm", cfg.vmID,
				map[string]any{"vm": cfg.vmID, "remote": remote, "tls": cfg.tls, "auth": cfg.auth}, err, remote)
		}
		return
	}
	if clientConn != raw {
		defer clientConn.Close()
	}

	backend, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		return
	}
	defer backend.Close()
	_ = backend.SetDeadline(time.Now().Add(15 * time.Second))
	if err := backendClientHandshake(backend); err != nil {
		return
	}
	_ = backend.SetDeadline(time.Time{})
	_ = clientConn.SetDeadline(time.Time{})

	m.app.Audit.Record("vnc", "vm.vnc_share.connect", "vm", cfg.vmID,
		map[string]any{"vm": cfg.vmID, "remote": remote, "tls": cfg.tls, "auth": cfg.auth}, nil, remote)
	relayStreams(clientConn, backend)
}

func relayStreams(a, b net.Conn) {
	done := make(chan struct{}, 2)
	copyDir := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}
	go copyDir(a, b)
	go copyDir(b, a)
	<-done
	_ = a.Close()
	_ = b.Close()
	<-done
}

// serverHandshake performs the external RFB handshake. When TLS is enabled it
// negotiates VeNCrypt (security type 19) and upgrades the connection with TLS.
// It returns the (possibly TLS-wrapped) connection after SecurityResult OK and
// before ClientInit, ready for raw relay with the backend.
func (m *VNCShareManager) serverHandshake(conn net.Conn, cfg vncShareSettings) (net.Conn, string, error) {
	if _, err := conn.Write([]byte(rfbVersion38)); err != nil {
		return nil, "", err
	}
	major, minor, err := readRFBVersion(conn)
	if err != nil {
		return nil, "", err
	}
	if major != 3 || minor < 8 {
		_ = writeNoSecurityTypes(conn, "仅支持 RFB 3.8")
		return nil, "", fmt.Errorf("不支持的 RFB 版本 %d.%d", major, minor)
	}

	types := []byte{1}
	if cfg.tls {
		types = []byte{19}
	} else if cfg.auth == model.VNCShareAuthPassword {
		types = []byte{2}
	}
	if err := writeAll(conn, append([]byte{byte(len(types))}, types...)); err != nil {
		return nil, "", err
	}
	chosen, err := readByte(conn)
	if err != nil {
		return nil, "", err
	}
	if !containsByte(types, chosen) {
		return nil, "", fmt.Errorf("不支持的 RFB 安全类型 %d", chosen)
	}

	authMethod := model.VNCShareAuthNone
	if cfg.tls {
		if cfg.tlsConfig == nil {
			tc, _, terr := m.ensureTLS()
			if terr != nil {
				return nil, "", terr
			}
			cfg.tlsConfig = tc
		}
		// VeNCrypt version 0.2 negotiation.
		if err := writeAll(conn, []byte{0, 2}); err != nil {
			return nil, "", err
		}
		ver := make([]byte, 2)
		if _, err := io.ReadFull(conn, ver); err != nil {
			return nil, "", err
		}
		if ver[0] != 0 || ver[1] != 2 {
			_ = writeAll(conn, []byte{1})
			return nil, "", fmt.Errorf("不支持的 VeNCrypt 版本 %d.%d", ver[0], ver[1])
		}
		if err := writeAll(conn, []byte{0}); err != nil {
			return nil, "", err
		}
		subtypes := []uint32{260, 257} // X509None, TLSNone
		if cfg.auth == model.VNCShareAuthPassword {
			subtypes = []uint32{261, 258} // X509Vnc, TLSVnc
		}
		buf := make([]byte, 1+4*len(subtypes))
		buf[0] = byte(len(subtypes))
		for i, st := range subtypes {
			binary.BigEndian.PutUint32(buf[1+i*4:], st)
		}
		if err := writeAll(conn, buf); err != nil {
			return nil, "", err
		}
		stb := make([]byte, 4)
		if _, err := io.ReadFull(conn, stb); err != nil {
			return nil, "", err
		}
		subtype := binary.BigEndian.Uint32(stb)
		if !containsU32(subtypes, subtype) {
			return nil, "", fmt.Errorf("不支持的 VeNCrypt 子类型 %d", subtype)
		}
		if subtype == 258 || subtype == 261 {
			authMethod = model.VNCShareAuthPassword
		}
		tlsConn := tls.Server(conn, cfg.tlsConfig)
		if err := tlsConn.Handshake(); err != nil {
			return nil, "", fmt.Errorf("TLS 握手失败: %w", err)
		}
		conn = tlsConn
	} else if chosen == 2 {
		authMethod = model.VNCShareAuthPassword
	}

	if authMethod == model.VNCShareAuthPassword {
		challenge := make([]byte, 16)
		if _, err := rand.Read(challenge); err != nil {
			return nil, "", err
		}
		if err := writeAll(conn, challenge); err != nil {
			return nil, "", err
		}
		response := make([]byte, 16)
		if _, err := io.ReadFull(conn, response); err != nil {
			return nil, "", err
		}
		expected := vncAuthResponse(cfg.password, challenge)
		if subtle.ConstantTimeCompare(response, expected) != 1 {
			_ = writeSecurityResult(conn, false, "VNC 认证失败")
			return nil, "", errVNCAuthFailed
		}
		if err := writeSecurityResult(conn, true, ""); err != nil {
			return nil, "", err
		}
	} else {
		if err := writeSecurityResult(conn, true, ""); err != nil {
			return nil, "", err
		}
	}
	return conn, authMethod, nil
}

// backendClientHandshake logs in to the local QEMU VNC backend (None auth,
// RFB 3.8) so that the external RFB session and backend are at the same point
// (right before ClientInit/ServerInit) and can then be relayed verbatim.
func backendClientHandshake(conn net.Conn) error {
	major, minor, err := readRFBVersion(conn)
	if err != nil {
		return err
	}
	if major != 3 || minor < 8 {
		return fmt.Errorf("VNC 后端 RFB 版本不受支持: %d.%d", major, minor)
	}
	if err := writeAll(conn, []byte(rfbVersion38)); err != nil {
		return err
	}
	n, err := readByte(conn)
	if err != nil {
		return err
	}
	if n == 0 {
		reason, _ := readU32(conn)
		if reason > 4096 {
			reason = 4096
		}
		rb := make([]byte, reason)
		_, _ = io.ReadFull(conn, rb)
		return fmt.Errorf("VNC 后端拒绝连接: %s", strings.TrimSpace(string(rb)))
	}
	types := make([]byte, n)
	if _, err := io.ReadFull(conn, types); err != nil {
		return err
	}
	if !containsByte(types, 1) {
		return errors.New("VNC 后端未提供 None 安全类型")
	}
	if err := writeAll(conn, []byte{1}); err != nil {
		return err
	}
	res, err := readU32(conn)
	if err != nil {
		return err
	}
	if res != 0 {
		return fmt.Errorf("VNC 后端安全检查失败 (%d)", res)
	}
	return nil
}

func readRFBVersion(r io.Reader) (int, int, error) {
	var b [12]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, 0, err
	}
	s := string(b[:])
	if len(s) != 12 || !strings.HasPrefix(s, "RFB ") || s[7] != '.' || s[11] != '\n' {
		return 0, 0, fmt.Errorf("无效的 RFB 版本标识 %q", s)
	}
	major, err := strconv.Atoi(s[4:7])
	if err != nil {
		return 0, 0, err
	}
	minor, err := strconv.Atoi(s[8:11])
	if err != nil {
		return 0, 0, err
	}
	return major, minor, nil
}

func readByte(r io.Reader) (byte, error) {
	var b [1]byte
	_, err := io.ReadFull(r, b[:])
	return b[0], err
}

func readU32(r io.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint32(b[:]), nil
}

func writeAll(w io.Writer, b []byte) error {
	_, err := w.Write(b)
	return err
}

func writeSecurityResult(w io.Writer, ok bool, reason string) error {
	if ok {
		return writeAll(w, []byte{0, 0, 0, 0})
	}
	if err := writeAll(w, []byte{0, 0, 0, 1}); err != nil {
		return err
	}
	rb := []byte(reason)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(rb)))
	if err := writeAll(w, l[:]); err != nil {
		return err
	}
	return writeAll(w, rb)
}

func writeNoSecurityTypes(w io.Writer, reason string) error {
	if err := writeAll(w, []byte{0}); err != nil {
		return err
	}
	rb := []byte(reason)
	var l [4]byte
	binary.BigEndian.PutUint32(l[:], uint32(len(rb)))
	if err := writeAll(w, l[:]); err != nil {
		return err
	}
	return writeAll(w, rb)
}

func containsByte(list []byte, v byte) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func containsU32(list []uint32, v uint32) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// vncAuthResponse implements RFC 6143 VNC Authentication. The password is
// truncated/padded to 8 bytes and each byte's bits are reversed to build the
// DES key, matching common VNC clients and servers.
func vncAuthResponse(password string, challenge []byte) []byte {
	var key [8]byte
	pb := []byte(password)
	for i := 0; i < 8; i++ {
		var c byte
		if i < len(pb) {
			c = pb[i]
		}
		key[i] = bits.Reverse8(c)
	}
	block, err := des.NewCipher(key[:])
	if err != nil || len(challenge) != 16 {
		return nil
	}
	out := make([]byte, 16)
	block.Encrypt(out[0:8], challenge[0:8])
	block.Encrypt(out[8:16], challenge[8:16])
	return out
}

func normalizeVNCAuth(auth string) string {
	if strings.EqualFold(strings.TrimSpace(auth), model.VNCShareAuthPassword) {
		return model.VNCShareAuthPassword
	}
	return model.VNCShareAuthNone
}

// ensureTLS loads the configured certificate pair or generates a persisted
// self-signed certificate under the data directory.
func (m *VNCShareManager) ensureTLS() (*tls.Config, string, error) {
	m.tlsMu.Lock()
	defer m.tlsMu.Unlock()
	if m.tlsConfig != nil {
		return m.tlsConfig, m.tlsFingerprint, nil
	}
	custom := m.app.Cfg.VNCTLSCert != "" || m.app.Cfg.VNCTLSKey != ""
	var certPath, keyPath string
	if custom {
		if m.app.Cfg.VNCTLSCert == "" || m.app.Cfg.VNCTLSKey == "" {
			return nil, "", errors.New("VIRTAGENT_VNC_TLS_CERT 与 VIRTAGENT_VNC_TLS_KEY 必须同时配置")
		}
		certPath, keyPath = m.app.Cfg.VNCTLSCert, m.app.Cfg.VNCTLSKey
	} else {
		certPath = filepath.Join(m.app.Cfg.VNCTLSDir(), "server.crt")
		keyPath = filepath.Join(m.app.Cfg.VNCTLSDir(), "server.key")
	}
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil && !custom {
		cert, err = generateSelfSignedCert(certPath, keyPath, m.app.Cfg.VNCShareListen)
	}
	if err != nil {
		return nil, "", err
	}
	leaf := cert.Leaf
	if leaf == nil && len(cert.Certificate) > 0 {
		leaf, _ = x509.ParseCertificate(cert.Certificate[0])
	}
	fp := ""
	if leaf != nil {
		sum := sha256.Sum256(leaf.Raw)
		parts := make([]string, len(sum))
		for i, b := range sum {
			parts[i] = fmt.Sprintf("%02X", b)
		}
		fp = "SHA256:" + strings.Join(parts, ":")
	}
	m.tlsConfig = &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	}
	m.tlsFingerprint = fp
	return m.tlsConfig, fp, nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(perm); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func generateSelfSignedCert(certPath, keyPath, listenHost string) (tls.Certificate, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, err
	}
	serialLimit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, serialLimit)
	if err != nil {
		return tls.Certificate{}, err
	}
	host, _ := os.Hostname()
	dnsSet := map[string]struct{}{
		"localhost":   {},
		"virtagentos": {},
	}
	if host != "" && host != "localhost" {
		dnsSet[host] = struct{}{}
	}
	lh := strings.Trim(strings.TrimSpace(listenHost), "[]")
	if lh != "" && lh != "*" && lh != "0.0.0.0" && lh != "::" && net.ParseIP(lh) == nil {
		dnsSet[lh] = struct{}{}
	}
	ipSet := map[string]net.IP{
		"127.0.0.1": net.ParseIP("127.0.0.1"),
		"::1":       net.ParseIP("::1"),
	}
	if ip := net.ParseIP(lh); ip != nil && !ip.IsUnspecified() {
		ipSet[ip.String()] = ip
	}
	if addrs, aerr := net.InterfaceAddrs(); aerr == nil {
		for _, a := range addrs {
			if ipn, ok := a.(*net.IPNet); ok && ipn.IP != nil && !ipn.IP.IsUnspecified() {
				ipSet[ipn.IP.String()] = ipn.IP
			}
		}
	}
	dnsNames := make([]string, 0, len(dnsSet))
	for n := range dnsSet {
		dnsNames = append(dnsNames, n)
	}
	sort.Strings(dnsNames)
	ips := make([]net.IP, 0, len(ipSet))
	ipKeys := make([]string, 0, len(ipSet))
	for k := range ipSet {
		ipKeys = append(ipKeys, k)
	}
	sort.Strings(ipKeys)
	for _, k := range ipKeys {
		ips = append(ips, ipSet[k])
	}
	now := time.Now()
	tmpl := x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "VirtAgentOS VNC", Organization: []string{"VirtAgentOS"}},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.AddDate(10, 0, 0),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              dnsNames,
		IPAddresses:           ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, &tmpl, &tmpl, &priv.PublicKey, priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		return tls.Certificate{}, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := writeFileAtomic(certPath, certPEM, 0o644); err != nil {
		return tls.Certificate{}, err
	}
	if err := writeFileAtomic(keyPath, keyPEM, 0o600); err != nil {
		return tls.Certificate{}, err
	}
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return tls.Certificate{}, err
	}
	cert.Leaf, _ = x509.ParseCertificate(der)
	return cert, nil
}
