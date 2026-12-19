package fnp2p

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"regexp"
	"sync"
	"sync/atomic"
	"time"

	"github.com/quic-go/quic-go"
)

// Tunnel owns a loopback HTTP proxy and a reconnecting, direct QUIC session.
// Its small API is shared by gomobile bindings and the desktop helper.
type Tunnel struct {
	mu     sync.Mutex
	active *session
	last   tunnelStatus
}

type session struct {
	ctx               context.Context
	cancel            context.CancelFunc
	listener          net.Listener
	server            *http.Server
	proxy             *tunnelProxy
	done              chan struct{}
	ready             chan struct{}
	once              sync.Once
	fnID, url         string
	listenAddress     string
	mu                sync.Mutex
	state             tunnelStatus
	everConnected     bool
	reconnectAttempts int
	attemptTimeout    time.Duration
	runAttempt        func(options, *report) error
	waitRetry         func(context.Context, time.Duration) bool
}
type tunnelStatus struct {
	Connected bool               `json:"connected"`
	Stage     string             `json:"stage"`
	URL       string             `json:"url"`
	Remote    string             `json:"remote,omitempty"`
	Error     string             `json:"error,omitempty"`
	Events    []tunnelDiagnostic `json:"events,omitempty"`
}
type tunnelDiagnostic struct {
	At      string `json:"at"`
	Stage   string `json:"stage"`
	Message string `json:"message"`
}
type report struct {
	CoordinateOK, P2pDataOK bool
	onEvent                 func(string, any)
}

func (r *report) add(stage string, detail any) {
	if r.onEvent != nil {
		r.onEvent(stage, detail)
	}
}

// NewTunnel creates an idle tunnel. No NAS password is needed by the transport.
func NewTunnel() *Tunnel { return &Tunnel{last: tunnelStatus{Stage: "stopped"}} }

var validFnID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

const (
	localProxyPort        = 5666
	connectAttemptTimeout = 15 * time.Second
	maxReconnectAttempts  = 5
)

func listenLoopbackProxy(preferredPort int) (net.Listener, error) {
	return listenProxy(preferredPort, "127.0.0.1")
}

func listenProxy(preferredPort int, listenAddress string) (net.Listener, error) {
	if listenAddress != "127.0.0.1" && listenAddress != "0.0.0.0" {
		return nil, fmt.Errorf("unsupported proxy listen address %q", listenAddress)
	}
	preferredAddr := net.JoinHostPort(listenAddress, fmt.Sprint(preferredPort))
	listener, preferredErr := net.Listen("tcp4", preferredAddr)
	if preferredErr == nil {
		return listener, nil
	}
	fallbackAddr := net.JoinHostPort(listenAddress, "0")
	listener, fallbackErr := net.Listen("tcp4", fallbackAddr)
	if fallbackErr != nil {
		return nil, fmt.Errorf("bind %s failed (%v), and ephemeral fallback failed: %w", preferredAddr, preferredErr, fallbackErr)
	}
	return listener, nil
}

// Start waits until direct HTTP traffic has been verified, then returns the
// local base URL. It prefers the official HTTP port and falls back to an
// ephemeral port when that port is occupied. Reconnection preserves this URL.
func (t *Tunnel) Start(fnID string) (string, error) {
	return t.StartWithListenAddress(fnID, "127.0.0.1")
}

// StartWithListenAddress starts the proxy on loopback or all IPv4 interfaces.
// The returned URL intentionally remains loopback for the local app's API client.
func (t *Tunnel) StartWithListenAddress(fnID, listenAddress string) (string, error) {
	if listenAddress == "" {
		listenAddress = "127.0.0.1"
	}
	if listenAddress != "127.0.0.1" && listenAddress != "0.0.0.0" {
		return "", fmt.Errorf("unsupported proxy listen address %q", listenAddress)
	}
	if !validFnID.MatchString(fnID) {
		return "", errors.New("invalid FNID")
	}
	t.mu.Lock()
	s := t.active
	if s != nil && (s.fnID != fnID || s.listenAddress != listenAddress) {
		t.active = nil
		s.stop()
		s = nil
	}
	if s == nil {
		listener, err := listenProxy(localProxyPort, listenAddress)
		if err != nil {
			t.mu.Unlock()
			return "", err
		}
		ctx, cancel := context.WithCancel(context.Background())
		s = &session{ctx: ctx, cancel: cancel, listener: listener, fnID: fnID, listenAddress: listenAddress, url: "http://127.0.0.1:" + fmt.Sprint(listener.Addr().(*net.TCPAddr).Port), done: make(chan struct{}), ready: make(chan struct{}), proxy: newTunnelProxy()}
		s.state = tunnelStatus{Stage: "connecting", URL: s.url}
		s.server = &http.Server{Handler: s.proxy.handler(), ReadHeaderTimeout: 15 * time.Second}
		t.active = s
		t.last = s.state
		go func() { _ = s.server.Serve(listener); cancel() }()
		go s.run()
	}
	t.mu.Unlock()
	timer := time.NewTimer(connectAttemptTimeout + 5*time.Second)
	defer timer.Stop()
	select {
	case <-s.ready:
		return s.url, nil
	case <-s.ctx.Done():
		s.mu.Lock()
		stage, message := s.state.Stage, s.state.Error
		s.mu.Unlock()
		if stage == "failed" && message != "" {
			return "", fmt.Errorf("P2P: %s", message)
		}
		return "", errors.New("P2P stopped")
	case <-timer.C:
		t.mu.Lock()
		if t.active == s {
			t.active = nil
			s.stop()
		}
		t.mu.Unlock()
		s.mu.Lock()
		message := s.state.Error
		if message == "" {
			message = "connection timed out"
		}
		s.state.Connected = false
		s.state.Stage = "failed"
		s.state.Error = message
		s.addDiagnosticLocked("failed", "连接超时，本轮探测已停止："+message)
		status := s.state
		status.Connected = false
		status.Events = append([]tunnelDiagnostic(nil), s.state.Events...)
		s.mu.Unlock()
		t.mu.Lock()
		t.last = status
		t.mu.Unlock()
		return "", fmt.Errorf("P2P: %s", message)
	}
}

// Stop releases sockets, active HTTP streams, timers and connection goroutines.
func (t *Tunnel) Stop() {
	t.mu.Lock()
	s := t.active
	t.active = nil
	t.mu.Unlock()
	if s != nil {
		s.stop()
		select {
		case <-s.done:
		case <-time.After(3 * time.Second):
		}
		s.mu.Lock()
		status := s.state
		status.Connected = false
		status.Stage = "stopped"
		status.Events = append([]tunnelDiagnostic(nil), s.state.Events...)
		s.mu.Unlock()
		t.mu.Lock()
		t.last = status
		t.mu.Unlock()
	}
}
func (s *session) stop() {
	s.cancel()
	_ = s.server.Close()
	_ = s.listener.Close()
	s.proxy.transport.CloseIdleConnections()
}

// StatusJSON returns a redacted status. It never returns session credentials.
func (t *Tunnel) StatusJSON() string {
	t.mu.Lock()
	s := t.active
	status := t.last
	t.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		status = s.state
		status.Events = append([]tunnelDiagnostic(nil), s.state.Events...)
		s.mu.Unlock()
		link := s.proxy.current.Load()
		status.Connected = link != nil && link.conn.Context().Err() == nil && s.ctx.Err() == nil
	}
	b, _ := json.Marshal(status)
	return string(b)
}

func (s *session) run() {
	defer close(s.done)
	defer s.stop()
	r := &report{onEvent: s.recordEvent}
	retry := time.Second
	for {
		if s.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if s.everConnected {
			if s.reconnectAttempts >= maxReconnectAttempts {
				message := fmt.Sprintf("自动重连已达 %d 次上限，连接停止", maxReconnectAttempts)
				s.markFailedLocked(message)
				s.mu.Unlock()
				return
			}
			s.reconnectAttempts++
			s.state.Stage = "reconnecting"
			s.addDiagnosticLocked("reconnecting", fmt.Sprintf("自动重连尝试 %d/%d", s.reconnectAttempts, maxReconnectAttempts))
		} else {
			s.state.Stage = "connecting"
		}
		s.state.Error = ""
		s.mu.Unlock()
		ctx, cancel := context.WithCancel(s.ctx)
		var connected atomic.Bool
		var timedOut atomic.Bool
		attemptTimeout := s.attemptTimeout
		if attemptTimeout <= 0 {
			attemptTimeout = connectAttemptTimeout
		}
		watchdog := time.AfterFunc(attemptTimeout, func() {
			if !connected.Load() {
				timedOut.Store(true)
				cancel()
			}
		})
		o := options{ctx: ctx, fnID: s.fnID, mode: "serve", stream: "same", control: "aes-cfb", salt: "auto", timeout: 12 * time.Second, insecure: true, punchTTL: -1}
		o.onPeer = func(peer quic.Connection, controlErrors <-chan error) error {
			connected.Store(true)
			watchdog.Stop()
			link := &peerLink{conn: peer}
			s.proxy.current.Store(link)
			s.proxy.transport.CloseIdleConnections()
			defer func() { s.proxy.current.CompareAndSwap(link, nil); s.proxy.transport.CloseIdleConnections() }()
			s.mu.Lock()
			s.everConnected = true
			s.state.Stage = "connected"
			s.state.Remote = peer.RemoteAddr().String()
			s.state.Error = ""
			s.mu.Unlock()
			s.once.Do(func() { close(s.ready) })
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-peer.Context().Done():
				return errors.New("peer disconnected")
			case err := <-controlErrors:
				return err
			}
		}
		runAttempt := s.runAttempt
		if runAttempt == nil {
			runAttempt = run
		}
		err := runAttempt(o, r)
		watchdog.Stop()
		cancel()
		if s.ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		if !s.everConnected {
			message := fmt.Sprint(err)
			if timedOut.Load() {
				message = fmt.Sprintf("首次连接超过 %s，探测已停止", attemptTimeout)
			}
			s.markFailedLocked(message)
			s.mu.Unlock()
			return
		}
		s.state.Stage = "reconnecting"
		message := fmt.Sprint(err)
		if timedOut.Load() {
			message = fmt.Sprintf("重连尝试超过 %s", attemptTimeout)
		}
		s.state.Error = message
		s.addDiagnosticLocked("reconnecting", s.state.Error)
		if s.reconnectAttempts >= maxReconnectAttempts {
			s.markFailedLocked(fmt.Sprintf("自动重连失败，已达到 %d 次上限：%s", maxReconnectAttempts, message))
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		if s.waitRetry != nil {
			if !s.waitRetry(s.ctx, retry) {
				return
			}
		} else {
			timer := time.NewTimer(retry)
			select {
			case <-s.ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		retry = min(15*time.Second, retry*2)
	}
}

func (s *session) markFailedLocked(message string) {
	s.state.Connected = false
	s.state.Stage = "failed"
	s.state.Error = message
	s.addDiagnosticLocked("failed", message)
}

// recordEvent keeps a compact, credential-free trace for the FN Connect debug
// screen. Protocol payloads and session identifiers are intentionally omitted.
func (s *session) recordEvent(stage string, detail any) {
	message := diagnosticMessage(stage, detail)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch stage {
	case "visit/info", "stun", "quic", "login", "nat_hole_resp", "hole_ok", "peer_quic":
		s.state.Stage = stage
	}
	if message != "" {
		s.addDiagnosticLocked(stage, message)
	}
}

func (s *session) addDiagnosticLocked(stage, message string) {
	s.state.Events = append(s.state.Events, tunnelDiagnostic{At: time.Now().UTC().Format(time.RFC3339Nano), Stage: stage, Message: message})
	if len(s.state.Events) > 60 {
		s.state.Events = append([]tunnelDiagnostic(nil), s.state.Events[len(s.state.Events)-60:]...)
	}
}

func diagnosticMessage(stage string, detail any) string {
	values, _ := detail.(map[string]any)
	text := func(key string) string {
		value, ok := values[key]
		if !ok {
			return ""
		}
		return fmt.Sprint(value)
	}
	switch stage {
	case "visit/info":
		return fmt.Sprintf("协调服务器 %s，STUN %s", text("server"), text("stunServer"))
	case "stun":
		return fmt.Sprintf("公网映射 %s，本地 UDP 端口 %s", text("mapped"), text("localPort"))
	case "ipv6_listen":
		return fmt.Sprintf("IPv6 已监听 %s；本机候选 %s", text("listenAddr6"), text("assisted"))
	case "ipv6_listen_unavailable":
		return fmt.Sprintf("IPv6 UDP 不可用：%s", text("error"))
	case "ipv6_local_unavailable":
		return fmt.Sprintf("未找到可用的公网 IPv6 地址：%s", text("error"))
	case "ipv6_fallback":
		return fmt.Sprintf("IPv6 打洞未成功，切换 IPv4：%s", text("error"))
	case "assisted_addrs_fallback":
		return fmt.Sprintf("网卡枚举受限，已通过默认路由获取本地候选：%s", text("addrs"))
	case "assisted_addrs_unavailable":
		return fmt.Sprintf("无法获取本地辅助地址：%s", text("error"))
	case "quic":
		return fmt.Sprintf("协调通道已建立：%s（%s）", text("remote"), text("alpn"))
	case "login":
		return fmt.Sprintf("设备认证成功，协议版本 %s", text("version"))
	case "nat_hole_resp":
		if message := text("error"); message != "" {
			return "打洞协商失败：" + message
		}
		return fmt.Sprintf("收到打洞候选：%s；辅助候选：%s", text("candidateAddrs"), text("assistedAddrs"))
	case "sid_timeout":
		return fmt.Sprintf("打洞等待超时：发送 %s 组，收到 %s 包", text("sends"), text("received"))
	case "sid_send_error":
		return fmt.Sprintf("UDP 探测发送失败：%s（%s）", text("remote"), text("error"))
	case "tnh1_receive":
		return fmt.Sprintf("收到对端打洞握手：%s", text("remote"))
	case "hole_ok":
		network := text("network")
		if network == "" {
			network = "udp4"
		}
		return fmt.Sprintf("UDP 打洞成功（%s）：本地 %s，对端 %s", network, text("local"), text("remote"))
	case "peer_quic":
		network := text("network")
		if network == "" {
			network = "udp4"
		}
		return fmt.Sprintf("P2P QUIC 直连已建立（%s）：%s", network, text("remote"))
	case "peer_http":
		return fmt.Sprintf("NAS HTTP 验证完成：HTTP %s，响应 %s 字节", text("status"), text("bodyBytes"))
	case "reconnecting":
		return "连接中断，准备重连：" + fmt.Sprint(detail)
	default:
		return ""
	}
}

type streamConn struct {
	quic.Stream
	local, remote net.Addr
}

func (c *streamConn) LocalAddr() net.Addr  { return c.local }
func (c *streamConn) RemoteAddr() net.Addr { return c.remote }
func (c *streamConn) Close() error         { c.Stream.CancelRead(0); c.Stream.CancelWrite(0); return nil }

type peerLink struct{ conn quic.Connection }
type tunnelProxy struct {
	current   atomic.Pointer[peerLink]
	transport *http.Transport
}

func newTunnelProxy() *tunnelProxy {
	p := &tunnelProxy{}
	p.transport = &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			link := p.current.Load()
			if link == nil {
				return nil, errors.New("P2P is connecting")
			}
			stream, err := link.conn.OpenStreamSync(ctx)
			if err != nil {
				return nil, err
			}
			return &streamConn{Stream: stream, local: link.conn.LocalAddr(), remote: link.conn.RemoteAddr()}, nil
		},
		MaxIdleConns: 32, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
	}
	return p
}
func (p *tunnelProxy) handler() http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = "http"
			pr.Out.URL.Host = "127.0.0.1"
			pr.Out.Host = "127.0.0.1:9018"
		},
		Transport: p.transport, FlushInterval: -1,
		ErrorHandler: func(w http.ResponseWriter, req *http.Request, err error) {
			w.Header().Set("Retry-After", "2")
			http.Error(w, "P2P reconnecting", http.StatusServiceUnavailable)
		},
	}
}
