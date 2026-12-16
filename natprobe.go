package fnp2p

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

func natProbe(udp *net.UDPConn, server, runID string, timeout time.Duration) (string, error) {
	remote, err := net.ResolveUDPAddr("udp4", strings.TrimPrefix(strings.TrimPrefix(server, "natprobe://"), "natprobe4://"))
	if err != nil {
		return "", err
	}
	tx, err := randomHex(12)
	if err != nil {
		return "", err
	}
	request, err := json.Marshal(map[string]any{"version": 1, "type": "request", "tx_id": tx, "timestamp": time.Now().UnixNano(), "node_run_id": runID, "network": "udp4"})
	if err != nil {
		return "", err
	}
	packet := append([]byte("TNP2"), request...)
	if _, err = udp.WriteToUDP(packet, remote); err != nil {
		return "", err
	}
	_ = udp.SetReadDeadline(time.Now().Add(timeout))
	defer udp.SetReadDeadline(time.Time{})
	buf := make([]byte, 65536)
	for {
		n, from, err := udp.ReadFromUDP(buf)
		if err != nil {
			return "", err
		}
		if !from.IP.Equal(remote.IP) || from.Port != remote.Port || !bytes.HasPrefix(buf[:n], []byte("TNP2")) {
			continue
		}
		var response struct {
			Type     string `json:"type"`
			TxID     string `json:"tx_id"`
			Observed string `json:"observed_addr"`
		}
		if json.Unmarshal(buf[4:n], &response) != nil || response.TxID != tx || response.Type != "response" {
			continue
		}
		if _, err := net.ResolveUDPAddr("udp4", response.Observed); err != nil {
			return "", fmt.Errorf("invalid TNP2 observed address: %w", err)
		}
		return response.Observed, nil
	}
}

func answerNatProbe(rw io.Writer, udp *net.UDPConn, value map[string]any, runID, mapped string, assisted []string, timeout time.Duration, r *report) error {
	observed := []string{}
	if servers, ok := value["stun_servers"].([]any); ok {
		for _, raw := range servers {
			server, ok := raw.(string)
			if !ok || strings.HasPrefix(server, "natprobe6://") {
				continue
			}
			addr, err := natProbe(udp, server, runID, min(timeout, 2*time.Second))
			if err != nil {
				r.add("natprobe_error", map[string]any{"server": server, "error": err.Error()})
				continue
			}
			observed = append(observed, addr)
		}
	}
	if len(observed) == 0 && mapped != "" {
		observed = append(observed, mapped)
	}
	natType, behavior := "EasyNAT", "BehaviorNoChange"
	for _, addr := range observed {
		if addr != mapped {
			natType = "HardNAT"
			behavior = "BehaviorPortChanged"
		}
	}
	return writeNatProbeResult(rw, value, observed, assisted, udp.LocalAddr().String(), natType, behavior, r)
}

func writeNatProbeResult(rw io.Writer, value map[string]any, observed, assisted []string, listenAddr, natType, behavior string, r *report) error {
	endpoints := append(append([]string{}, observed...), assisted...)
	payload := map[string]any{"request_id": value["request_id"], "requester_run_id": value["requester_run_id"], "target_run_id": value["target_run_id"], "addrs": observed, "assisted_addrs": assisted, "endpoints": endpoints, "direct_reflector_addrs": observed, "listen_addr": listenAddr, "nat_type": natType, "behavior": behavior, "probe_source": "shared-existing-listener", "reused_existing_udp": true}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	frame := append(stringField(1, "NatHoleNatProbeResult"), bytesField(2, body)...)
	if err := writeFrame(rw, 19, frame); err != nil {
		return err
	}
	r.add("natprobe_result_sent", payload)
	return nil
}
