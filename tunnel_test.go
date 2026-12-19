package fnp2p

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func newPolicyTestSession(t *testing.T) *session {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	proxy := newTunnelProxy()
	s := &session{
		ctx: ctx, cancel: cancel, listener: listener, proxy: proxy,
		done: make(chan struct{}), ready: make(chan struct{}),
	}
	s.server = &http.Server{Handler: proxy.handler()}
	t.Cleanup(func() {
		s.stop()
		proxy.transport.CloseIdleConnections()
	})
	return s
}

func TestInitialConnectionFailureStopsAfterOneAttempt(t *testing.T) {
	s := newPolicyTestSession(t)
	attempts := 0
	s.runAttempt = func(options, *report) error {
		attempts++
		return errors.New("peer unavailable")
	}
	s.run()
	if attempts != 1 {
		t.Fatalf("attempts=%d, want one bounded initial attempt", attempts)
	}
	if s.state.Stage != "failed" || !strings.Contains(s.state.Error, "peer unavailable") {
		t.Fatalf("status=%+v, want a final failed state", s.state)
	}
}

func TestReconnectStopsAtConfiguredLimit(t *testing.T) {
	s := newPolicyTestSession(t)
	s.everConnected = true
	attempts := 0
	s.runAttempt = func(options, *report) error {
		attempts++
		return errors.New("peer unavailable")
	}
	s.waitRetry = func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil }
	s.run()
	if attempts != maxReconnectAttempts {
		t.Fatalf("attempts=%d, want %d", attempts, maxReconnectAttempts)
	}
	if s.state.Stage != "failed" || !strings.Contains(s.state.Error, "5 次上限") {
		t.Fatalf("status=%+v, want retries to stop with a visible limit", s.state)
	}
}

func TestInitialAttemptWatchdogCancelsAndFails(t *testing.T) {
	s := newPolicyTestSession(t)
	s.attemptTimeout = 25 * time.Millisecond
	started := time.Now()
	s.runAttempt = func(o options, _ *report) error {
		<-o.ctx.Done()
		return o.ctx.Err()
	}
	s.run()
	if elapsed := time.Since(started); elapsed < 25*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("watchdog returned after %s", elapsed)
	}
	if s.state.Stage != "failed" || !strings.Contains(s.state.Error, "首次连接超过") {
		t.Fatalf("status=%+v, want a visible initial timeout failure", s.state)
	}
}

func TestTunnelRejectsInvalidID(t *testing.T) {
	tunnel := NewTunnel()
	for _, id := range []string{"", "../../", "http://example.com", "a b"} {
		if _, err := tunnel.Start(id); err == nil {
			t.Fatalf("accepted invalid FNID %q", id)
		}
	}
	tunnel.Stop()
}

func TestListenLoopbackProxyFallsBackWhenPreferredPortIsOccupied(t *testing.T) {
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	preferredPort := occupied.Addr().(*net.TCPAddr).Port

	listener, err := listenLoopbackProxy(preferredPort)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()

	addr := listener.Addr().(*net.TCPAddr)
	if addr.Port == preferredPort {
		t.Fatalf("listener used occupied preferred port %d", preferredPort)
	}
	if !addr.IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("listener bound to %s, want loopback", addr.IP)
	}
}

func TestListenPunchUDPFallsBackWhenPreferredPortIsOccupied(t *testing.T) {
	occupied, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	preferredPort := occupied.LocalAddr().(*net.UDPAddr).Port

	conn, err := listenPunchUDP(preferredPort)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	addr := conn.LocalAddr().(*net.UDPAddr)
	if addr.Port == preferredPort {
		t.Fatalf("UDP socket used occupied preferred port %d", preferredPort)
	}
	if !addr.IP.Equal(net.IPv4zero) {
		t.Fatalf("UDP socket bound to %s, want all IPv4 interfaces", addr.IP)
	}
}

func TestListenPunchSocketsShareIPv4AndIPv6Port(t *testing.T) {
	sockets, err := listenPunchSockets(0)
	if err != nil {
		t.Fatal(err)
	}
	defer sockets.close()
	if sockets.v6 == nil {
		t.Skip("IPv6 UDP unavailable in test environment")
	}
	port4 := sockets.v4.LocalAddr().(*net.UDPAddr).Port
	port6 := sockets.v6.LocalAddr().(*net.UDPAddr).Port
	if port4 != port6 {
		t.Fatalf("IPv4 port=%d IPv6 port=%d, want same port", port4, port6)
	}
}

func TestTunnelDiagnosticsKeepSafeConnectionDetails(t *testing.T) {
	s := &session{}
	s.recordEvent("control_msg", map[string]any{"bodyJSON": "secret-token"})
	s.recordEvent("peer_quic", map[string]any{
		"remote": "203.0.113.5:9018",
		"token":  "secret-token",
	})

	if len(s.state.Events) != 1 {
		t.Fatalf("events=%+v, want only the safe peer event", s.state.Events)
	}
	event := s.state.Events[0]
	stamp, err := time.Parse(time.RFC3339Nano, event.At)
	if err != nil || time.Since(stamp).Abs() > time.Second {
		t.Fatalf("diagnostic timestamp=%q err=%v, want a current timestamp with timezone", event.At, err)
	}
	if event.Stage != "peer_quic" || !strings.Contains(event.Message, "203.0.113.5:9018") {
		t.Fatalf("event=%+v, want the peer endpoint", event)
	}
	if strings.Contains(event.Message, "secret-token") {
		t.Fatalf("diagnostic exposed a credential: %+v", event)
	}
}

// Run explicitly against the owner's device: FN_P2P_TEST_FNID=<id> go test -run TestLive -v.
func TestLiveTunnel(t *testing.T) {
	id := os.Getenv("FN_P2P_TEST_FNID")
	if id == "" {
		t.Skip("live device not requested")
	}
	tunnel := NewTunnel()
	defer tunnel.Stop()
	url, err := tunnel.Start(id)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 20 * time.Second}
	var group sync.WaitGroup
	for i := 0; i < 4; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			response, err := client.Get(url + "/")
			if err != nil {
				t.Error(err)
				return
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != 200 || len(body) == 0 {
				t.Errorf("HTTP %d bytes=%d err=%v", response.StatusCode, len(body), err)
			}
		}()
	}
	group.Wait()
	request, _ := http.NewRequest("GET", url+"/", nil)
	request.Header.Set("Range", "bytes=0-63")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != 206 || len(body) != 64 {
		t.Fatalf("Range HTTP %d bytes=%d err=%v", response.StatusCode, len(body), err)
	}
	t.Logf("parallel HTTP=200; Range=206 (%d bytes)", len(body))
	var state tunnelStatus
	if err := json.Unmarshal([]byte(tunnel.StatusJSON()), &state); err != nil || !state.Connected {
		t.Fatalf("status=%s err=%v", tunnel.StatusJSON(), err)
	}
	t.Logf("direct peer=%s local=%s", state.Remote, state.URL)
	tunnel.Stop()
	if _, err := client.Get(url + "/"); err == nil {
		t.Fatal("proxy still accepts requests after Stop")
	}
}

func TestListenProxyCanBindAllIPv4Interfaces(t *testing.T) {
	listener, err := listenProxy(0, "0.0.0.0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if !listener.Addr().(*net.TCPAddr).IP.Equal(net.IPv4zero) {
		t.Fatalf("listener bound to %s, want all IPv4 interfaces", listener.Addr())
	}
}

func TestListenProxyRejectsUnsupportedAddress(t *testing.T) {
	if _, err := listenProxy(0, "::"); err == nil {
		t.Fatal("accepted unsupported listen address")
	}
}

func TestListenLoopbackProxyRemainsLoopbackByDefault(t *testing.T) {
	listener, err := listenLoopbackProxy(0)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if !listener.Addr().(*net.TCPAddr).IP.Equal(net.ParseIP("127.0.0.1")) {
		t.Fatalf("listener bound to %s, want loopback", listener.Addr())
	}
}
