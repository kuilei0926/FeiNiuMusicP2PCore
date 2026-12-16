package fnp2p

import (
	"net"
	"strconv"
	"testing"
)

func TestRoutedAssistedAddrsRejectsInvalidPort(t *testing.T) {
	if _, err := routedAssistedAddrs(0, "192.0.2.1:3478"); err == nil {
		t.Fatal("expected invalid port error")
	}
}

func TestRoutedAssistedAddrsSkipsLoopback(t *testing.T) {
	if _, err := routedAssistedAddrs(41234, "127.0.0.1:3478"); err == nil {
		t.Fatal("expected no routed local IPv4 address error")
	}
}

func TestRoutedAssistedAddrsUsesDefaultRouteSource(t *testing.T) {
	addrs, err := routedAssistedAddrs(41234, "223.5.5.5:3478")
	if err != nil {
		t.Skipf("no default IPv4 route in test environment: %v", err)
	}
	if len(addrs) == 0 {
		t.Fatal("expected a routed local address")
	}
	host, port, err := net.SplitHostPort(addrs[0])
	if err != nil {
		t.Fatalf("invalid address %q: %v", addrs[0], err)
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() == nil || ip.IsLoopback() || ip.IsUnspecified() {
		t.Fatalf("unexpected source address %q", host)
	}
	if port != strconv.Itoa(41234) {
		t.Fatalf("port=%q, want 41234", port)
	}
}
