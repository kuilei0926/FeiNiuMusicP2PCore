package fnp2p

import (
	"bytes"
	"encoding/json"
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

func TestNatProbeResultAdvertisesIPv6Listener(t *testing.T) {
	var out bytes.Buffer
	value := map[string]any{
		"request_id":       "request",
		"requester_run_id": "requester",
		"target_run_id":    "target",
	}
	if err := writeNatProbeResult(
		&out,
		value,
		[]string{"192.0.2.1:41234"},
		[]string{"[2001:db8::1]:41234"},
		"0.0.0.0:41234",
		"[::]:41234",
		"EasyNAT",
		"BehaviorNoChange",
		&report{},
	); err != nil {
		t.Fatal(err)
	}
	typ, body, err := readFrame(&out)
	if err != nil {
		t.Fatal(err)
	}
	if typ != 19 {
		t.Fatalf("type=%d, want 19", typ)
	}
	fs, err := fields(body)
	if err != nil {
		t.Fatal(err)
	}
	if textValue(fs, 1) != "NatHoleNatProbeResult" {
		t.Fatalf("event=%q", textValue(fs, 1))
	}
	var payload map[string]any
	for _, f := range fs {
		if f.number == 2 && f.wire == 2 {
			if err := json.Unmarshal(f.data, &payload); err != nil {
				t.Fatal(err)
			}
		}
	}
	if payload["listen_addr"] != "0.0.0.0:41234" || payload["listen_addr6"] != "[::]:41234" {
		t.Fatalf("listener payload=%v", payload)
	}
	if got := payload["endpoints"].([]any); len(got) != 2 || got[1] != "[2001:db8::1]:41234" {
		t.Fatalf("endpoints=%v", got)
	}
}
