package fnp2p

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strconv"
	"time"
)

var stunCookie = []byte{0x21, 0x12, 0xa4, 0x42}

var publicIPv6RouteTargets = []string{
	"[2400:3200::1]:53",
	"[240e:1f:1::1]:53",
	"[2001:4860:4860::8888]:53",
}

func parseBinding(b, tx []byte) (string, error) {
	if len(tx) != 12 || len(b) < 20 || !bytes.Equal(b[4:8], stunCookie) || !bytes.Equal(b[8:20], tx) {
		return "", errors.New("unrelated STUN packet")
	}
	if binary.BigEndian.Uint16(b[:2]) != 0x0101 {
		return "", errors.New("not a STUN Binding Success")
	}
	size := int(binary.BigEndian.Uint16(b[2:4]))
	if size%4 != 0 || len(b) != size+20 {
		return "", errors.New("invalid STUN message length")
	}
	var mapped string
	for p := 20; p < len(b); {
		if p+4 > len(b) {
			return "", errors.New("truncated STUN attribute header")
		}
		typ := binary.BigEndian.Uint16(b[p : p+2])
		n := int(binary.BigEndian.Uint16(b[p+2 : p+4]))
		p += 4
		padded := (n + 3) &^ 3
		if padded > len(b)-p {
			return "", errors.New("truncated STUN attribute")
		}
		value := b[p : p+n]
		p += padded
		if typ != 0x20 && typ != 1 {
			continue
		}
		if len(value) < 4 {
			return "", errors.New("invalid STUN address")
		}
		ipLen := 4
		switch value[1] {
		case 1:
		case 2:
			ipLen = 16
		default:
			return "", errors.New("unknown STUN address family")
		}
		if len(value) != 4+ipLen {
			return "", errors.New("invalid STUN address length")
		}
		port := binary.BigEndian.Uint16(value[2:4])
		ip := append(net.IP(nil), value[4:]...)
		if typ == 0x20 {
			port ^= 0x2112
			mask := append(append([]byte(nil), stunCookie...), tx...)
			for i := range ip {
				ip[i] ^= mask[i]
			}
		}
		addr := net.JoinHostPort(ip.String(), strconv.Itoa(int(port)))
		if typ == 0x20 {
			return addr, nil
		}
		mapped = addr
	}
	if mapped != "" {
		return mapped, nil
	}
	return "", errors.New("STUN response has no mapped address")
}

func binding(conn *net.UDPConn, server string, timeout time.Duration) (string, error) {
	remote, err := net.ResolveUDPAddr("udp4", server)
	if err != nil {
		return "", err
	}
	request := make([]byte, 20)
	binary.BigEndian.PutUint16(request[:2], 1)
	copy(request[4:8], stunCookie)
	if _, err := rand.Read(request[8:]); err != nil {
		return "", err
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return "", err
	}
	defer conn.SetDeadline(time.Time{})
	if _, err = conn.WriteToUDP(request, remote); err != nil {
		return "", err
	}
	b := make([]byte, 2048)
	for {
		n, source, err := conn.ReadFromUDP(b)
		if err != nil {
			return "", err
		}
		if !source.IP.Equal(remote.IP) || source.Port != remote.Port {
			continue
		}
		if n < 20 || !bytes.Equal(b[8:20], request[8:20]) {
			continue
		}
		return parseBinding(b[:n], request[8:20])
	}
}

func assistedAddrs(port int) ([]string, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid local UDP port %d", port)
	}
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			return nil, err
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
		}
	}
	return out, nil
}

// routedAssistedAddrs discovers the local IPv4 source address without
// enumerating interfaces. Android denies netlink interface dumps to normal
// applications, but connecting an unbound UDP socket still lets the kernel
// select the source address for the default route without sending any packet.
func routedAssistedAddrs(port int, targets ...string) ([]string, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid local UDP port %d", port)
	}
	seen := map[string]bool{}
	var out []string
	var lastErr error
	for _, target := range targets {
		if target == "" {
			continue
		}
		remote, err := net.ResolveUDPAddr("udp4", target)
		if err != nil {
			lastErr = err
			continue
		}
		conn, err := net.DialUDP("udp4", nil, remote)
		if err != nil {
			lastErr = err
			continue
		}
		local := conn.LocalAddr().(*net.UDPAddr).IP
		_ = conn.Close()
		if local == nil || local.IsLoopback() || local.IsLinkLocalUnicast() || local.IsUnspecified() {
			continue
		}
		addr := net.JoinHostPort(local.String(), strconv.Itoa(port))
		if !seen[addr] {
			seen[addr] = true
			out = append(out, addr)
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no routed local IPv4 address")
}

// assistedIPv6Addrs prefers full interface enumeration, then falls back to an
// unbound UDP6 route lookup on Android where netlink interface dumps are
// denied. Public IPv6 addresses are globally reachable, so the same listener
// port is both the local assisted candidate and the mapped endpoint.
func assistedIPv6Addrs(port int, routeTargets ...string) ([]string, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid local UDP port %d", port)
	}
	ifaces, err := net.Interfaces()
	var out []string
	if err == nil {
		for _, ifc := range ifaces {
			if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, addrsErr := ifc.Addrs()
			if addrsErr != nil {
				continue
			}
			for _, addr := range addrs {
				ipNet, ok := addr.(*net.IPNet)
				if !ok {
					continue
				}
				ip := ipNet.IP.To16()
				if ip == nil || ip.To4() != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLinkLocalUnicast() {
					continue
				}
				out = appendUnique(out, net.JoinHostPort(ip.String(), strconv.Itoa(port)))
			}
		}
	}
	if len(out) > 0 {
		return out, nil
	}
	routed, routedErr := routedAssistedIPv6(port, routeTargets...)
	if len(routed) > 0 {
		return routed, nil
	}
	if err != nil {
		return nil, err
	}
	return nil, routedErr
}

func routedAssistedIPv6(port int, targets ...string) ([]string, error) {
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid local UDP port %d", port)
	}
	var out []string
	var lastErr error
	for _, target := range targets {
		if target == "" {
			continue
		}
		remote, err := net.ResolveUDPAddr("udp6", target)
		if err != nil {
			lastErr = err
			continue
		}
		conn, err := net.DialUDP("udp6", nil, remote)
		if err != nil {
			lastErr = err
			continue
		}
		local := conn.LocalAddr().(*net.UDPAddr).IP
		_ = conn.Close()
		if local == nil || local.To4() != nil || !local.IsGlobalUnicast() || local.IsPrivate() || local.IsLinkLocalUnicast() {
			continue
		}
		out = appendUnique(out, net.JoinHostPort(local.String(), strconv.Itoa(port)))
	}
	if len(out) > 0 {
		return out, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no routed global IPv6 address")
}

func appendUnique(values []string, additions ...string) []string {
	seen := make(map[string]bool, len(values))
	for _, value := range values {
		seen[value] = true
	}
	for _, value := range additions {
		if value != "" && !seen[value] {
			seen[value] = true
			values = append(values, value)
		}
	}
	return values
}
