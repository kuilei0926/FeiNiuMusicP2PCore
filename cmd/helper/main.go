package main

import (
	"bufio"
	"encoding/json"
	fnp2p "feiniumusic.local/fnp2p"
	"flag"
	"fmt"
	"os"
)

// One JSON line per command/response; credentials never cross this interface.
type startResult struct {
	url string
	err error
}

func main() {
	fnID := flag.String("fnid", "", "FNID")
	listenAddress := flag.String("listen", "127.0.0.1", "HTTP proxy listen address: 127.0.0.1 or 0.0.0.0")
	flag.Parse()
	tunnel := fnp2p.NewTunnel()
	defer tunnel.Stop()
	started := make(chan startResult, 1)
	go func() {
		url, err := tunnel.StartWithListenAddress(*fnID, *listenAddress)
		started <- startResult{url: url, err: err}
	}()

	// Read commands while the tunnel is still connecting so status requests can
	// return live STUN, coordination, and hole-punch diagnostics.
	commands := make(chan string, 8)
	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			commands <- scanner.Text()
		}
		close(commands)
	}()
	for {
		select {
		case result := <-started:
			started = nil
			if result.err != nil {
				status := json.RawMessage(tunnel.StatusJSON())
				b, _ := json.Marshal(map[string]any{"error": result.err.Error(), "status": status})
				fmt.Println(string(b))
				return
			}
			b, _ := json.Marshal(map[string]string{"url": result.url})
			fmt.Println(string(b))
		case command, ok := <-commands:
			if !ok || command == "stop" {
				tunnel.Stop()
				return
			}
			if command == "status" {
				status := json.RawMessage(tunnel.StatusJSON())
				b, _ := json.Marshal(map[string]any{"type": "status", "status": status})
				fmt.Println(string(b))
			}
		}
	}
}
