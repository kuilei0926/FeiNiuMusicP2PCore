package fnp2p

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"

	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/net/ipv4"
)

func encodeDatagram(plain []byte, secret, salt string) ([]byte, error) {
	key := pbkdf2.Key([]byte(secret), []byte(salt), 64, 16, sha1.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, aes.BlockSize+len(plain))
	if _, err := io.ReadFull(rand.Reader, out[:aes.BlockSize]); err != nil {
		return nil, err
	}
	cipher.NewCFBEncrypter(block, out[:aes.BlockSize]).XORKeyStream(out[aes.BlockSize:], plain)
	return out, nil
}

func decodeDatagram(packet []byte, secret, salt string) ([]byte, error) {
	if len(packet) < aes.BlockSize {
		return nil, errors.New("short encrypted datagram")
	}
	key := pbkdf2.Key([]byte(secret), []byte(salt), 64, 16, sha1.New)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	out := make([]byte, len(packet)-aes.BlockSize)
	cipher.NewCFBDecrypter(block, packet[:aes.BlockSize]).XORKeyStream(out, packet[aes.BlockSize:])
	return out, nil
}

func sidPacket(body []byte, secret, salt string) ([]byte, error) {
	var plain bytes.Buffer
	if err := writeFrame(&plain, 17, body); err != nil {
		return nil, err
	}
	return encodeDatagram(plain.Bytes(), secret, salt)
}

type holeControl struct {
	Version   int      `json:"version"`
	Type      string   `json:"type"`
	Sid       string   `json:"sid"`
	TxID      string   `json:"tx_id,omitempty"`
	Timestamp int64    `json:"timestamp,omitempty"`
	Observed  string   `json:"observed,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"`
}

func holeControlPacket(c holeControl, key, salt string) ([]byte, error) {
	plain, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	encrypted, err := encodeDatagram(plain, key, salt)
	if err != nil {
		return nil, err
	}
	return append([]byte("TNH1"), encrypted...), nil
}

func punch(udp *net.UDPConn, network, sid, key, salt string, targets, endpoints []string, ttl int, timeout time.Duration, quietTimeout bool, r *report) (*net.UDPAddr, error) {
	if sid == "" || key == "" {
		return nil, errors.New("missing SID session credentials")
	}
	tx, err := randomHex(8)
	if err != nil {
		return nil, fmt.Errorf("SID transaction id: %w", err)
	}
	nonce, err := randomHex(4)
	if err != nil {
		return nil, fmt.Errorf("SID nonce: %w", err)
	}
	body := append(stringField(1, tx), stringField(2, sid)...)
	body = append(body, stringField(4, nonce)...)
	out, err := sidPacket(body, key, salt)
	if err != nil {
		return nil, fmt.Errorf("SID encode: %w", err)
	}
	seen := map[string]bool{}
	var remotes []*net.UDPAddr
	for _, target := range targets {
		if strings.HasPrefix(target, "feature:") || strings.HasPrefix(target, "classify:") {
			continue
		}
		isV6 := strings.HasPrefix(target, "[")
		if (network == "udp6") != isV6 {
			continue
		}
		if target == "" || seen[target] {
			continue
		}
		seen[target] = true
		remote, resolveErr := net.ResolveUDPAddr(network, target)
		if resolveErr != nil {
			r.add("sid_send_error", map[string]any{"remote": target, "error": resolveErr.Error()})
			continue
		}
		remotes = append(remotes, remote)
	}
	if len(remotes) == 0 {
		return nil, errors.New("no UDP candidates")
	}
	deadline := time.Now().Add(timeout)
	nextSend := time.Time{}
	sends, received := 0, 0
	var ipConn *ipv4.Conn
	var originalTTL int
	var ttlErr error
	if network == "udp4" {
		ipConn = ipv4.NewConn(udp)
		originalTTL, ttlErr = ipConn.TTL()
	}
	defer udp.SetReadDeadline(time.Time{})
	buf := make([]byte, 64*1024)
	for {
		if time.Now().After(deadline) {
			if !quietTimeout {
				r.add("sid_timeout", map[string]any{"sends": sends, "received": received, "targets": len(remotes), "network": network})
			}
			return nil, errors.New("SID receive timed out")
		}
		if !time.Now().Before(nextSend) {
			if network == "udp4" && ttl > 0 && ttlErr == nil {
				_ = ipConn.SetTTL(ttl)
			}
			for _, remote := range remotes {
				if _, err := udp.WriteToUDP(out, remote); err != nil {
					r.add("sid_send_error", map[string]any{"remote": remote.String(), "error": err.Error()})
				} else {
					sends++
					if nextSend.IsZero() {
						r.add("sid_send", map[string]any{"remote": remote.String(), "bytes": len(out), "ttl": ttl, "transactionId": tx})
					}
				}
			}
			if network == "udp4" && ttl > 0 && ttlErr == nil {
				_ = ipConn.SetTTL(originalTTL)
			}
			for _, remote := range remotes {
				for _, kind := range []string{"ping", "call-me-maybe"} {
					packet, err := holeControlPacket(holeControl{Version: 1, Type: kind, Sid: sid, TxID: tx, Timestamp: time.Now().UnixNano(), Endpoints: endpoints}, key, salt)
					if err != nil {
						return nil, err
					}
					_, _ = udp.WriteToUDP(packet, remote)
				}
			}
			nextSend = time.Now().Add(300 * time.Millisecond)
		}
		_ = udp.SetReadDeadline(minTime(deadline, nextSend))
		n, from, err := udp.ReadFromUDP(buf)
		if err != nil {
			if e, ok := err.(net.Error); ok && e.Timeout() {
				continue
			}
			return nil, fmt.Errorf("SID receive: %w", err)
		}
		received++
		if received <= 5 {
			r.add("udp_receive", map[string]any{"remote": from.String(), "bytes": n, "prefix": fmt.Sprintf("%x", buf[:min(n, 4)])})
		}
		if bytes.HasPrefix(buf[:n], []byte("TNH1")) {
			plain, err := decodeDatagram(buf[4:n], key, salt)
			var c holeControl
			if err != nil || json.Unmarshal(plain, &c) != nil || c.Sid != sid || c.Version != 1 {
				continue
			}
			r.add("tnh1_receive", map[string]any{"type": c.Type, "remote": from.String(), "sidMatched": true, "endpoints": c.Endpoints})
			if c.Type == "ping" {
				reply, err := holeControlPacket(holeControl{Version: 1, Type: "pong", Sid: sid, TxID: c.TxID, Timestamp: time.Now().UnixNano(), Observed: from.String()}, key, salt)
				if err != nil {
					return nil, err
				}
				_, _ = udp.WriteToUDP(reply, from)
			}
			if c.Type == "pong" && c.TxID == tx {
				return from, nil
			}
			if !seen[from.String()] {
				seen[from.String()] = true
				remotes = append(remotes, from)
			}
			for _, addr := range c.Endpoints {
				if (network == "udp6") != strings.HasPrefix(addr, "[") {
					continue
				}
				if !seen[addr] {
					if remote, err := net.ResolveUDPAddr(network, addr); err == nil {
						seen[addr] = true
						remotes = append(remotes, remote)
					}
				}
			}
			continue
		}
		plain, err := decodeDatagram(buf[:n], key, salt)
		if err != nil {
			continue
		}
		typ, body, err := readFrame(bytes.NewReader(plain))
		if err != nil || typ != 17 {
			continue
		}
		fs, err := fields(body)
		if err != nil || textValue(fs, 2) != sid {
			continue
		}
		response := false
		var reply []byte
		for _, f := range fs {
			if f.number == 3 {
				response = f.integer != 0
			}
			if f.wire == 2 {
				reply = append(reply, bytesField(f.number, f.data)...)
			}
		}
		r.add("sid_receive", map[string]any{"remote": from.String(), "bytes": n, "sidMatched": true, "response": response})
		if !response {
			reply = append(reply, uintField(3, 1)...)
			out, err := sidPacket(reply, key, salt)
			if err != nil {
				return nil, err
			}
			if _, err := udp.WriteToUDP(out, from); err != nil {
				return nil, err
			}
			r.add("sid_reply", map[string]any{"remote": from.String(), "bytes": len(out)})
		}
		return from, nil
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func hasIPv6Candidate(targets []string) bool {
	for _, target := range targets {
		if strings.HasPrefix(target, "feature:") || strings.HasPrefix(target, "classify:") {
			continue
		}
		if strings.HasPrefix(target, "[") {
			return true
		}
	}
	return false
}

func hasIPv4Candidate(targets []string) bool {
	for _, target := range targets {
		if target == "" || strings.HasPrefix(target, "feature:") || strings.HasPrefix(target, "classify:") || strings.HasPrefix(target, "[") {
			continue
		}
		return true
	}
	return false
}
