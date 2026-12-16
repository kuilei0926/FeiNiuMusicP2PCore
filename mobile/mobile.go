package mobile

import (
	"encoding/json"
	fnp2p "feiniumusic.local/fnp2p"
	"sync"
)

var mu sync.Mutex
var tunnel *fnp2p.Tunnel

// Start starts the common Go engine. The JSON API is identical on both mobile platforms.
func Start(fnID string) string {
	return StartWithListenAddress(fnID, "127.0.0.1")
}

// StartWithListenAddress starts the proxy on loopback or all IPv4 interfaces.
func StartWithListenAddress(fnID, listenAddress string) string {
	mu.Lock()
	if tunnel != nil {
		tunnel.Stop()
	}
	current := fnp2p.NewTunnel()
	tunnel = current
	mu.Unlock()
	url, err := current.StartWithListenAddress(fnID, listenAddress)
	if err != nil {
		status := json.RawMessage(current.StatusJSON())
		current.Stop()
		b, _ := json.Marshal(map[string]any{"error": err.Error(), "status": status})
		return string(b)
	}
	b, _ := json.Marshal(map[string]string{"url": url})
	return string(b)
}

func Status() string {
	mu.Lock()
	current := tunnel
	mu.Unlock()
	if current == nil {
		b, _ := json.Marshal(map[string]any{"stage": "stopped", "connected": false})
		return string(b)
	}
	return current.StatusJSON()
}

func Stop() {
	mu.Lock()
	current := tunnel
	tunnel = nil
	mu.Unlock()
	if current != nil {
		current.Stop()
	}
}
